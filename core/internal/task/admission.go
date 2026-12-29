package task

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/admission"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/relay"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	errPinnedCredential    = errors.New("original task account is unavailable")
	errParentPending       = errors.New("parent task has not completed successfully")
	errUnavailable         = errors.New("task admission temporarily unavailable")
	errCreateWindow        = errors.New("model creation rate limit exceeded")
	errNoCreationGrant     = errors.New("local task creation grant expired or spent")
	errIdempotencyDisabled = errors.New("Idempotency-Key is not enabled for this model and organization")
	errIdempotencyConflict = errors.New("idempotency key already used for a different request")
	errRemoteConflict      = errors.New("upstream task identity conflict")
	errStaleRun            = errors.New("task has a newer owner or revision")
)

// Admission and dispatch have different charging points. A replay checks GateKey,
// a new claim consumes the creation window, each actual attempt takes a dispatch slot.
type DispatchGate interface {
	AcquireDispatch(ctx context.Context, ch *relay.Channel, requestID string, attempt int, class string) (release func(), code int)
}

// media.workflow is an opt-in policy. No writer is enabled by migration alone.
// Shared readers are granted explicitly per organization and API key.
type mediaPolicy struct {
	PauseEnhancement     bool `json:"pause_enhancement"`
	PauseWorkflowCleanup bool `json:"pause_workflow_cleanup"`
	RawMediaInputs       []struct {
		ChannelID uint64  `json:"channel_id"`
		ConfigID  *uint64 `json:"channel_config_id"`
	} `json:"raw_media_inputs"`
	DisableArtifactAPI bool                   `json:"disable_artifact_api"`
	DisabledAdapters   []string               `json:"disabled_adapters"`
	Capabilities       []videoCapability      `json:"capabilities"`
	DisableAssetReuse  bool                   `json:"disable_asset_reuse"`
	PauseDelivery      bool                   `json:"pause_delivery"`
	OrgIDs             []uint64               `json:"org_ids"`
	Models             map[string]modelPolicy `json:"models"`
	SharedReaders      map[uint64][]uint64    `json:"shared_readers"`
	AccountScopes      map[uint64]string      `json:"account_scopes"`
}
type modelPolicy struct {
	CreateRPM  int `json:"create_rpm"`
	TimeoutSec int `json:"timeout_seconds"`
	BindSec    int `json:"bind_seconds"`
}

func (s *Service) policy(ctx context.Context) (mediaPolicy, error) {
	return s.loadPolicy(ctx, nil)
}

func (s *Service) loadPolicy(ctx context.Context, create *SubmitInput) (mediaPolicy, error) {
	var cfg mediaPolicy
	if s.DB.Dialector.Name() != "postgres" {
		return cfg, nil
	}
	var row struct{ Value string }
	err := s.DB.WithContext(ctx).Table("ext_settings").Select("value").Where("name=?", "media.workflow").Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return cfg, nil
	}
	if err != nil {
		return cfg, errUnavailable
	}
	if create != nil {
		return policyForCreate([]byte(row.Value), create)
	}
	if json.Unmarshal([]byte(row.Value), &cfg) != nil {
		return cfg, errUnavailable
	}
	return cfg, nil
}
func (p mediaPolicy) enabled(org uint64, model string) bool {
	_, ok := p.Models[model]
	return ok && slices.Contains(p.OrgIDs, org)
}
func denyUnavailable(c *gin.Context) {
	c.Header("Retry-After", "2")
	taskErr(c, http.StatusServiceUnavailable, errUnavailable.Error())
}

func (s *Service) gateVideoCreate(c *gin.Context, key *identity.APIKey, model string) bool {
	return s.checkFeature(c, key, false) && s.gateTaskKey(c, key, model)
}

func (s *Service) gateTaskKey(c *gin.Context, key *identity.APIKey, model string) bool {
	if s.Gate == nil {
		denyUnavailable(c)
		return false
	}
	if code, msg, ok := s.Gate.GateKey(key, c.ClientIP(), model); !ok {
		if code == 429 {
			c.Header("Retry-After", "60")
		}
		taskErr(c, code, msg)
		return false
	}
	return true
}

func (s *Service) checkFeature(c *gin.Context, key *identity.APIKey, image bool) bool {
	ent, err := identity.LoadEntitlements(s.DB.WithContext(c.Request.Context()), key.OrgID)
	if err != nil {
		denyUnavailable(c)
		return false
	}
	if image && !ent.FeatureImages {
		if relay.VendorFamily(c.Request.Context()) == "alibaba" {
			taskErr(c, 403, "image generation is not enabled for this organization")
		} else {
			mjResp(c, 4, "image generation is not enabled for this organization", "")
		}
		return false
	}
	if !image && !ent.FeatureVideo {
		taskErr(c, 403, "video generation is not enabled for this organization")
		return false
	}
	return true
}

// Bind the authenticated caller once, including the model allowlist used
// when a draft points to another task. Never accept identity from the body.
func (s *Service) submitHTTP(c *gin.Context, key *identity.APIKey, in SubmitInput) (*Task, error) {
	in.OrgID, in.UserID, in.APIKeyID = key.OrgID, key.UserID, key.ID
	in.GroupName, in.modelLimits = key.GroupName, key.ModelLimits
	in.RequestPath, in.InboundPath = c.Request.URL.Path, c.Request.URL.Path
	in.RequestBaseURL = InferPublicBaseURL(c.Request, s.DB)
	in.IdempotencyKey = strings.TrimSpace(c.GetHeader("Idempotency-Key"))
	if len(in.IdempotencyKey) > 256 || len(c.Request.Header.Values("Idempotency-Key")) > 1 {
		return nil, &UpstreamRejectedError{400, "invalid Idempotency-Key"}
	}
	ctx := context.WithValue(c.Request.Context(), submitterKey{}, key)
	if rl, ok := s.routeAuthority(); ok {
		pinned, err := rl.PinRoute(ctx)
		if err != nil {
			return nil, errUnavailable
		}
		ctx = pinned
	}
	t, err := s.Submit(ctx, in)
	if t != nil && t.WorkflowVersion == 2 && in.IdempotencyKey != "" {
		c.Header("Idempotency-Retention", "86400")
	}
	// A replay of a terminal vendor rejection must not turn into a new
	// success envelope. Do not replay stored upstream diagnostics to clients.
	if err == nil && t != nil && t.Status == StatusFailed && t.ReasonCode == submitRejected && relay.VendorFamily(ctx) != "" {
		if in.host != nil {
			return nil, errHostRejected
		}
		if t.Provider == "midjourney" && t.FailReason == "submit rejected: "+mjQueueFull {
			return nil, &UpstreamRejectedError{StatusCode: http.StatusTooManyRequests, Message: mjQueueFull}
		}
		return nil, &UpstreamRejectedError{StatusCode: 400, Message: "task parameters were rejected"}
	}
	return t, err
}

// keepClaim is true on a failed keyed admission that may already have spent
// a window. Only the initial owner can rule out a debit before a takeover.
func (s *Service) checkCreateWindow(ctx context.Context, in SubmitInput, run *taskRun, limit int) (keepClaim bool, err error) {
	if run != nil && run.Admitted {
		return false, nil
	}
	keyed := run != nil && run.IdempotencyKey != nil
	resuming := keyed && run.LeaseEpoch > 1
	if s.Gate == nil {
		if run != nil {
			return resuming, errUnavailable
		}
		return false, nil // Internal legacy callers have no HTTP admission pipeline.
	}
	var rpm int
	if rl, ok := s.routeAuthority(); ok {
		rates, ok := rl.PlanCreationRates(in.OrgID, in.Model, limit)
		if !ok {
			return resuming, errUnavailable
		}
		rpm = rates.OrgRPM
		var taskID string
		if keyed {
			taskID = run.TaskID
		}
		// A takeover must confirm any previous coordinator debit. A
		// fresh owner can use local credit, including a concurrent refill.
		var status int
		var uncertain bool
		if keyed && run.LeaseEpoch == 1 {
			if hot := rates.LocalGrant(); hot != nil {
				keep, localErr := s.tryLocalCreation(ctx, in, run, limit, rpm, hot)
				if !errors.Is(localErr, errNoCreationGrant) {
					return keep, localErr
				}
			}
			var held *admission.TaskGrant
			held, status, uncertain = rates.FreshCreation(ctx, taskID)
			if held != nil {
				keep, localErr := s.tryLocalCreation(ctx, in, run, limit, rpm, held)
				if errors.Is(localErr, errNoCreationGrant) {
					return false, errCreateWindow
				}
				return keep, localErr
			}
		} else {
			status, uncertain = rates.Reserve(ctx, taskID)
		}
		if status == http.StatusTooManyRequests {
			return resuming || uncertain, errCreateWindow
		}
		if status != 0 {
			return resuming || uncertain, errUnavailable
		}
	} else {
		allowed, cap := s.Gate.AllowModelRate(in.OrgID, in.Model)
		if !allowed || !s.Gate.AllowModelCreateRPM(in.Model, limit) {
			return resuming, errCreateWindow
		}
		rpm = cap
	}
	if s.DB.Dialector.Name() != "postgres" {
		return false, nil
	}
	_, err = s.commitCreation(ctx, in, run, limit, rpm, nil)
	// Even a definite PG refusal happens after the coordinator's debit.
	if err != nil && keyed {
		if errors.Is(err, errCreateWindow) {
			return true, errCreateWindow
		}
		return true, errUnavailable
	}
	return false, err
}

func (s *Service) tryLocalCreation(ctx context.Context, in SubmitInput, run *taskRun, limit, rpm int, local *admission.TaskGrant) (bool, error) {
	spent, err := s.commitCreation(ctx, in, run, limit, rpm, local.Take)
	if err == nil {
		return false, nil
	}
	if spent != nil {
		// COMMIT may have succeeded. A locking read waits for its outcome,
		// whereas a snapshot could still see the uncommitted owner's old row.
		check, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		q := ownedReservation(s.DB.WithContext(check), run).Where("NOT admitted").
			Clauses(clause.Locking{Strength: "UPDATE"}).Select("task_id")
		if q.Take(&taskRun{}).Error != nil {
			return true, errUnavailable
		}
	}
	local.Refund(ctx)
	if errors.Is(err, errNoCreationGrant) || errors.Is(err, errCreateWindow) {
		return false, err
	}
	return false, errUnavailable
}

// Only the in-memory grant callback is allowed inside the PG transaction.
// Spend it last, after both buckets and the lease-fenced admitted bit.
func (s *Service) commitCreation(ctx context.Context, in SubmitInput, run *taskRun, limit, rpm int, take func() *admission.Receipt) (*admission.Receipt, error) {
	var grant *admission.Receipt
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, window := range []struct {
			bucket string
			limit  int
		}{
			{"model:" + in.Model, limit}, {fmt.Sprintf("org:%d:%s", in.OrgID, in.Model), rpm},
		} {
			if window.limit <= 0 {
				continue
			}
			res := tx.Exec(`INSERT INTO task_create_windows(bucket,minute,used)
                VALUES(?,floor(extract(epoch FROM transaction_timestamp())/60)::bigint,1)
                ON CONFLICT (bucket,minute) DO UPDATE SET used=task_create_windows.used+1
                WHERE task_create_windows.used < ?`, window.bucket, window.limit)
			if res.Error != nil {
				return errUnavailable
			}
			if res.RowsAffected != 1 {
				return errCreateWindow
			}
		}
		if run == nil {
			return nil
		}
		owner := activeReservation(tx, run)
		if take != nil {
			owner = owner.Where("NOT admitted")
		}
		if err := requireChange(owner.Updates(map[string]any{
			"admitted": true, "asset_reuse_disabled": run.AssetReuseDisabled,
		})); err != nil {
			return err
		}
		if take != nil {
			grant = take()
			if grant == nil {
				return errNoCreationGrant
			}
		}
		return nil
	})
	if err == nil && run != nil {
		run.Admitted = true
	}
	return grant, err
}

// A missing Redis or PG acknowledgement can mean a committed operation.
// Drop only the lease. A new owner reads admitted from PG and reuses the
// original task ID if it still has to confirm the window. If PG is offline,
// the existing lease and detached-reservation deadlines remain the fallback.
func (s *Service) releaseAdmissionLease(run *taskRun) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = ownedReservation(s.DB.WithContext(ctx), run).UpdateColumn("lease_until", gorm.Expr("clock_timestamp()")).Error
}

func (s *Service) taskScope(ctx context.Context, key *identity.APIKey, allowShare bool) (*gorm.DB, mediaPolicy, error) {
	cfg, err := s.policy(ctx)
	if err != nil {
		return nil, cfg, err
	}
	q := s.DB.WithContext(ctx).Model(&Task{}).Where("org_id=?", key.OrgID)
	if !allowShare || !slices.Contains(cfg.SharedReaders[key.OrgID], key.ID) {
		q = q.Where("api_key_id=?", key.ID)
	} else {
		// All public aliases and paginated lists must apply the same owner
		// rule before LIMIT. Historical rows don't need a JSON conversion.
		operation := "request_meta_json::json -> 'media_host' ->> 'operation'"
		if q.Dialector.Name() == "sqlite" {
			operation = "json_extract(request_meta_json, '$.media_host.operation')"
		}
		q = q.Where(`api_key_id=? OR CASE WHEN workflow_version=2 AND request_meta_json LIKE ?
			THEN (`+operation+`)='video' ELSE TRUE END`, key.ID, `%"media_host"%`)
	}
	if strings.TrimSpace(key.ModelLimits) != "" {
		models := strings.Split(key.ModelLimits, ",")
		for i := range models {
			models[i] = strings.TrimSpace(models[i])
		}
		q = q.Where("model IN ?", models)
	}
	if providers := relay.VendorProviders(ctx); providers != nil {
		q = filterTaskProviders(q, providers)
	}
	return q, cfg, nil
}

func filterTaskProviders(q *gorm.DB, providers []string) *gorm.DB {
	if q.Dialector.Name() == "postgres" {
		q = q.Where("(workflow_version=1 AND provider IN ?) OR (workflow_version=2 AND EXISTS(SELECT 1 FROM task_runs r WHERE r.task_id=tasks.task_id AND r.org_id=tasks.org_id AND r.api_key_id=tasks.api_key_id AND r.origin_provider IN ?))", providers, providers)
	} else {
		q = q.Where("provider IN ?", providers)
	}
	return q
}

func (s *Service) getForKey(ctx context.Context, key *identity.APIKey, id string, allowShare bool) (*Task, error) {
	return readTaskSnapshot(ctx, s, func(view *Service) (*Task, error) {
		q, cfg, err := view.taskScope(ctx, key, allowShare)
		if err != nil {
			return nil, err
		}
		t, err := view.taskWithRun(ctx, q.Where("task_id=?", id))
		if err != nil {
			return nil, err
		}
		if err := view.loadCustomerView(ctx, t, &cfg); err != nil {
			return nil, err
		}
		return t, nil
	})
}

type taskListFilter struct {
	providers, ids []string
	status, model  string
	offset, limit  int
}
type taskListPage struct {
	rows  []Task
	total int64
}

func (s *Service) listForKey(c *gin.Context, key *identity.APIKey, filter taskListFilter) (taskListPage, bool) {
	var cursor uint64
	if raw := c.Query("cursor"); raw != "" {
		id, err := strconv.ParseUint(raw, 10, 63)
		if err != nil || id == 0 {
			taskErr(c, 400, "invalid task cursor")
			return taskListPage{}, false
		}
		cursor = id
		filter.offset = 0
	}
	ctx := c.Request.Context()
	page, err := readTaskSnapshot(ctx, s, func(view *Service) (taskListPage, error) {
		var page taskListPage
		q, cfg, err := view.taskScope(ctx, key, true)
		if err != nil {
			return page, err
		}
		q = filterTaskProviders(q, filter.providers)
		if cursor != 0 {
			q = q.Where("id < ?", cursor)
		}
		if filter.status != "" {
			q = q.Where("status = ?", filter.status)
		}
		if filter.model != "" {
			q = q.Where("model = ?", filter.model)
		}
		if filter.ids != nil {
			q = q.Where("task_id IN ?", filter.ids)
		} else {
			if err := q.Count(&page.total).Error; err != nil {
				return page, err
			}
			q = q.Offset(filter.offset).Limit(filter.limit)
		}
		if err := q.Order("id DESC").Find(&page.rows).Error; err != nil {
			return page, err
		}
		if err := view.loadListArtifacts(ctx, key.OrgID, page.rows, cfg.DisableArtifactAPI); err != nil {
			return page, err
		}
		return page, nil
	})
	if err != nil {
		denyUnavailable(c)
		return taskListPage{}, false
	}
	return page, true
}
