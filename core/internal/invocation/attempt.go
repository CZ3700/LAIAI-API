package invocation

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"time"

	"github.com/laiai/laiai-next/core/internal/dberr"
	"github.com/laiai/laiai-next/core/internal/idgen"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// One immutable final observation per outbound attempt. Microsecond offsets
// use the same monotonic origin on the host. Zero indicates no observation.
// No client data, URL, model arguments or raw error is allowed in this table.
type Attempt struct {
	RequestID      string    `gorm:"primaryKey" json:"request_id"`
	Attempt        int       `gorm:"primaryKey;autoIncrement:false" json:"attempt"`
	EventSeq       int       `gorm:"primaryKey;autoIncrement:false" json:"event_seq"`
	OrgID          uint64    `json:"-"`
	ChannelID      uint64    `json:"-"`
	ConfigID       uint64    `json:"-"`
	RouteRevision  uint64    `json:"route_revision"`
	Protocol       string    `json:"protocol"`
	Operation      string    `json:"operation"`
	AdapterVersion string    `json:"adapter_version"`
	Stream         bool      `json:"stream"`
	Terminal       string    `json:"terminal"`
	Delivery       string    `json:"delivery"`
	Effect         string    `json:"effect"`
	RetryReason    string    `json:"retry_reason,omitempty"`
	ErrorFamily    string    `json:"error_family,omitempty"`
	StatusCode     int       `json:"status_code"`
	OutputTokens   int64     `json:"output_tokens,omitempty"`
	UsagePresent   bool      `json:"usage_present"`
	Committed      bool      `json:"committed"`
	Reused         bool      `json:"reused"`
	Frames         int       `json:"frames"`
	AdmittedUs     int64     `json:"admitted_us,omitempty"`
	QueueUs        int64     `json:"queue_us,omitempty"`
	RoutedUs       int64     `json:"routed_us,omitempty"`
	DispatchUs     int64     `json:"dispatch_us,omitempty"`
	DNSUs          int64     `json:"dns_us,omitempty"`
	ConnectUs      int64     `json:"connect_us,omitempty"`
	TLSUs          int64     `json:"tls_us,omitempty"`
	FirstByteUs    int64     `json:"first_byte_us,omitempty"`
	FirstContentUs int64     `json:"first_content_us,omitempty"`
	FirstWriteUs   int64     `json:"first_write_us,omitempty"`
	LastContentUs  int64     `json:"last_content_us,omitempty"`
	LastWriteUs    int64     `json:"last_write_us,omitempty"`
	CanceledUs     int64     `json:"canceled_us,omitempty"`
	ReleasedUs     int64     `json:"released_us"`
	CreatedAt      time.Time `json:"created_at"`
}

func (Attempt) TableName() string { return "invocation_attempts" }

type requestKey struct{}

// WithRequestID uses a private key so no inbound header ever becomes the
// authoritative join key. Media operations retain their tsk_ namespace.
func WithRequestID(ctx context.Context, media bool) (context.Context, string) {
	if id := RequestID(ctx); id != "" {
		return ctx, id
	}
	return WithFreshRequestID(ctx, media)
}

// WithFreshRequestID identifies a new logical call on an existing socket.
func WithFreshRequestID(ctx context.Context, media bool) (context.Context, string) {
	var id string
	if media {
		id = idgen.NewTaskLogID()
	} else {
		id = idgen.NewLogID()
	}
	return context.WithValue(ctx, requestKey{}, id), id
}
func RequestID(ctx context.Context) string { v, _ := ctx.Value(requestKey{}).(string); return v }

type attemptQueue struct {
	input   chan Attempt
	dropped atomic.Int64
	paused  atomic.Bool
}

func (r *Recorder) PauseAttempts(pause bool) {
	if r != nil {
		r.attempts.paused.Store(pause)
	}
}
func (r *Recorder) AttemptDrops() int64 {
	if r == nil {
		return 0
	}
	return r.attempts.dropped.Load()
}
func (r *Recorder) RecordAttempt(a Attempt) {
	if r == nil || r.attempts.input == nil || r.attempts.paused.Load() {
		return
	}
	r.inFlight.Add(1)
	defer r.inFlight.Add(-1)
	if r.closing.Load() || a.OrgID == 0 || a.Attempt < 1 || a.EventSeq < 1 || len(a.RequestID) != 30 || !(strings.HasPrefix(a.RequestID, "log_") || strings.HasPrefix(a.RequestID, "tsk_")) {
		r.attempts.dropped.Add(1)
		return
	}
	select {
	case r.attempts.input <- a:
	default:
		r.attempts.dropped.Add(1)
	}
}
func (r *Recorder) attemptWorker() {
	defer r.wg.Done()
	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()
	batch := make([]Attempt, 0, 128)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		db := r.db.WithContext(ctx)
		err := dberr.RetryCompletion(db, func(q *gorm.DB) error {
			return q.Clauses(clause.OnConflict{DoNothing: true}).Create(&batch).Error
		})
		cancel()
		if err != nil {
			total := r.attempts.dropped.Add(int64(len(batch)))
			r.log.Warn("attempt detail batch unavailable", "dropped", len(batch), "total", total)
		}
		clear(batch)
		batch = batch[:0]
	}
	for {
		select {
		case a, ok := <-r.attempts.input:
			if !ok {
				flush()
				return
			}
			batch = append(batch, a)
			if len(batch) == cap(batch) {
				flush()
			}
		case <-ticker.C:
			flush()
		}
	}
}

// LoadAttempts reads the first bounded page for short internal traces.
// Interactive callers should use LoadAttemptPage to traverse longer histories.
func LoadAttempts(ctx context.Context, db *gorm.DB, org uint64, id string) ([]Attempt, error) {
	var rows []Attempt
	if org == 0 || id == "" {
		return nil, gorm.ErrRecordNotFound
	}
	err := db.WithContext(ctx).Where("org_id=? AND request_id=?", org, id).Order("attempt,event_seq").Limit(attemptPageSize).Find(&rows).Error
	return rows, err
}

// Called only by cmd/migrate with the dedicated maintenance flag. PostgreSQL checks the exact parent
// before expiring partitions. Taking locks is bounded even during long reads.
func MaintainAttempts(ctx context.Context, db *gorm.DB) error {
	if db == nil || db.Dialector.Name() != "postgres" {
		return nil
	}
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SET LOCAL lock_timeout='250ms'").Error; err != nil {
			return err
		}
		if err := tx.Exec("SELECT laiai_attempt_partitions()").Error; err != nil {
			return err
		}
		var expired []string
		if err := tx.Raw(`SELECT c.relname FROM pg_catalog.pg_inherits i
           JOIN pg_catalog.pg_class c ON c.oid=i.inhrelid
           JOIN pg_catalog.pg_class p ON p.oid=i.inhparent AND p.relnamespace=c.relnamespace
           WHERE i.inhparent='invocation_attempts'::regclass AND c.relispartition
             AND c.relname ~ '^inv_attempt_(log|tsk)_[0-9]{8}$'
             AND right(c.relname,8)<to_char((now() AT TIME ZONE 'UTC')::date-30,'YYYYMMDD') LIMIT 8`).Scan(&expired).Error; err != nil {
			return err
		}
		for _, table := range expired {
			if !strings.HasPrefix(table, "inv_attempt_") || len(table) != 24 || strings.ContainsAny(table, "'\".") {
				return errors.New("unexpected attempt partition")
			}
			if err := tx.Exec(`DROP TABLE "` + table + `"`).Error; err != nil {
				return err
			}
		}
		return nil
	})
}
