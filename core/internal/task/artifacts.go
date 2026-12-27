package task

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/relay"
	"gorm.io/gorm"
)

// Artifact only exists inside the adapter boundary or encrypted at rest.
// A customer sees an ArtifactView and a scoped platform URL.
type Artifact struct {
	MJButtons             []mjButton             `json:"mj_buttons,omitempty"`
	DashScope             *relay.DashScopeImages `json:"dashscope,omitempty"`
	ItemID                string                 `json:"item_id,omitempty"` // private provider identity, never an ArtifactView field
	PrimaryOrdinal        int
	Kind                  string
	URL, Ref, Text        string
	Title                 string `json:"title,omitempty"`
	MediaType, Resolution string
	DurationMS            int64
	DurationSource        string
	ExpiresAt             *time.Time
}

type ArtifactView struct {
	PrimaryOrdinal int        `json:"primary_ordinal,omitempty"`
	Kind           string     `json:"kind"`
	Ordinal        int        `json:"ordinal"`
	URL            string     `json:"url" gorm:"-"`
	State          string     `json:"state"`
	ByteSize       int64      `json:"byte_size,omitempty"`
	MediaType      string     `json:"media_type,omitempty"`
	Resolution     string     `json:"resolution,omitempty"`
	DurationMS     int64      `json:"duration_ms,omitempty"`
	DurationSource string     `json:"duration_source"`
	ExpiresAt      *time.Time `json:"expires_at,omitempty"`
}

type taskArtifact struct {
	TaskID                             string
	Stage                              int
	OrgID                              uint64
	ParentID, Visibility, ReferenceEnc string
	ArtifactView
}

// Query envelopes may omit the ID. When several documented aliases are
// present they must all refer to the same task, never a nested output ID.
type queryIdentity struct {
	ID     string `json:"id"`
	TaskID string `json:"task_id"`
}

func matchesQueryID(remote string, reported ...string) bool {
	for _, id := range reported {
		if remote != "" && id != "" && id != remote {
			return false
		}
	}
	return true
}
func (q queryIdentity) matches(remote string) bool {
	return matchesQueryID(remote, q.ID, q.TaskID)
}

type correlatedQuery interface {
	ParseQueryFor(resp *http.Response, remote string) (QueryResult, error)
}

func parseTaskQuery(ad Adaptor, resp *http.Response, remote string) (QueryResult, error) {
	if scoped, ok := ad.(correlatedQuery); ok {
		return scoped.ParseQueryFor(resp, remote)
	}
	return ad.ParseQuery(resp)
}

func durationMS(v float64) int64 {
	if !(v > 0) || v >= float64(math.MaxInt64)/1000 {
		return 0
	}
	return int64(math.Round(v * 1000))
}

func (r *QueryResult) addArtifact(kind, raw string, duration any) *Artifact {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	a := Artifact{Kind: kind, URL: strings.TrimSpace(raw)}
	switch kind {
	case "video", "audio", "image":
		if n, ok := anyFloat64(duration); ok && durationMS(n) > 0 {
			a.DurationMS = durationMS(n)
			a.DurationSource = "provider"
		}
		if r.ResultURL == "" {
			r.ResultURL = a.URL
			if a.DurationMS > 0 {
				r.Duration = float64(a.DurationMS) / 1000
				r.DurationSource = a.DurationSource
			}
		}
	case "last_frame":
		if r.LastFrameURL == "" {
			r.LastFrameURL = a.URL
		}
	}
	r.Artifacts = append(r.Artifacts, a)
	return &r.Artifacts[len(r.Artifacts)-1]
}

func (r *QueryResult) addSecondary(kind, raw string, primary int) {
	if a := r.addArtifact(kind, raw, nil); a != nil {
		a.PrimaryOrdinal = primary
		if primary > 0 && primary < len(r.Artifacts) {
			a.ItemID = r.Artifacts[primary-1].ItemID
		}
	}
}

type videoOutput struct {
	ID           json.RawMessage `json:"id"`
	Resolution   string          `json:"resolution"`
	URL          string          `json:"url"`
	CoverURL     string          `json:"cover_url"`
	LastFrameURL string          `json:"last_frame_url"`
	Duration     any             `json:"duration"`
}

type itemIDs map[string]bool

func (seen itemIDs) parse(raw json.RawMessage) (string, error) {
	id, valid := providerScalarID(raw)
	if !valid || id != "" && (!validRemoteID(id) || seen[id]) {
		return "", errRemoteConflict
	}
	if id != "" {
		seen[id] = true
	}
	return id, nil
}

func (r *QueryResult) addVideoOutputs(items []videoOutput) error {
	seen := make(itemIDs, len(items))
	for _, item := range items {
		id, err := seen.parse(item.ID)
		if err != nil {
			return err
		}
		a := r.addArtifact("video", item.URL, item.Duration)
		if a == nil {
			// A missing primary must not shift its cover onto another output.
			return errUnavailable
		}
		a.ItemID, a.Resolution = id, item.Resolution
	}
	for i, item := range items {
		r.addSecondary("cover", item.CoverURL, i+1)
	}
	for i, item := range items {
		r.addSecondary("last_frame", item.LastFrameURL, i+1)
	}
	return nil
}

func artifactPath(taskID string, ordinal int) string {
	return fmt.Sprintf("/v1/tasks/%s/artifacts/%d/content", taskID, ordinal)
}

func expectedKind(t *Task) string {
	switch {
	case t.Provider == "midjourney" && (t.Action == "describe" || t.Action == "shorten"):
		return "text"
	case t.Provider == "midjourney" && t.Action == "video":
		return "video"
	case t.Provider == "midjourney" || t.Modality == "image":
		return "image"
	case t.Provider == "suno" && t.Model == "suno_lyrics":
		return "text"
	case t.Provider == "suno" || t.Modality == "audio":
		return "audio"
	}
	return "video"
}

// Resolve file IDs outside any transaction. A temporary failure is still an
// incomplete delivery. The original ID remains available for link renewal.
func (s *Service) resolveArtifact(ctx context.Context, t *Task, a *Artifact, allowPrivate bool) bool {
	if a.Kind == "text" {
		return a.Text != "" && a.URL == "" && a.Ref == ""
	}
	if a.Ref != "" && a.URL == "" {
		ch, credID, credential, enc, err := s.continuationChannel(ctx, t)
		if err != nil {
			return false
		}
		fwd, err := s.fixedRoute(t, ch)
		if err != nil {
			return false
		}
		ad, err := s.taskAdaptor(ctx, ch, fwd, t.OrgID, t.APIKeyID, t.dispatchModel(), t.TaskID, t)
		if err != nil {
			return false
		}
		switch impl := ad.(type) {
		case ResultFetcher:
			if s.validateDispatchCredential(ctx, ch, t.OrgID, credID, t.dispatchModel(), enc) != nil {
				return false
			}
			slot, err := s.continuationSlot(ctx, t, ch, t.run.PollCount, credID, t.dispatchModel(), enc)
			if err != nil {
				return false
			}
			defer slot.Close()
			slot.sent = true
			a.URL, err = impl.FetchResultURL(slot.Context, s.credentialClient(ch, t.OrgID, credID, t.dispatchModel(), enc), ch, credential, a.Ref)
			slot.outcome(nil, err)
			if err != nil {
				return false
			}
		case *nativeVeoTask:
			if ch.Provider == "vertex" {
				return a.MediaType != "" && a.MediaType == vertexVideoMediaType(t.UpstreamTaskID, a.Ref)
			}
			return relay.ValidateAdvancedUpstreamURL(a.Ref, allowPrivate) == nil
		case veoTask:
			return relay.ValidateAdvancedUpstreamURL(a.Ref, allowPrivate) == nil
		case soraTask:
			return a.Ref == t.UpstreamTaskID
		case ContentStreamer:
			return true
		default:
			return false
		}
	}
	return a.URL != "" && relay.ValidateAdvancedUpstreamURL(a.URL, allowPrivate) == nil
}

// Keep provider order within each type, with the first principal result at 1.
// The main task, progress events and callback metadata never contain the raw URI.
func (s *Service) prepareArtifacts(ctx context.Context, t *Task, result *QueryResult) bool {
	expected := expectedKind(t)
	meta := parseTaskRequestMeta(t.RequestMetaJSON)
	artifacts := result.Artifacts
	if expected == "text" && result.textProduct != nil {
		artifacts = []Artifact{*result.textProduct}
	}
	if len(artifacts) == 0 && (result.ResultURL != "" || result.ResultRef != "") {
		artifacts = []Artifact{{Kind: expected, URL: result.ResultURL, Ref: result.ResultRef}}
		if result.LastFrameURL != "" {
			artifacts = append(artifacts, Artifact{Kind: "last_frame", URL: result.LastFrameURL, PrimaryOrdinal: 1})
		}
	}
	if len(artifacts) == 0 || len(artifacts) > 256 || artifacts[0].Kind != expected {
		return false
	}
	allowPrivate := relay.AllowPrivateFromDB(s.DB.WithContext(ctx))
	main, last := 0, 0
	for i := range artifacts {
		a := &artifacts[i]
		switch a.Kind {
		case expected:
			main++
			if a.Resolution == "" {
				a.Resolution = result.Resolution
			}
			if a.DurationMS == 0 && (a.Kind == "video" || a.Kind == "audio") {
				if ms := durationMS(result.Duration); ms > 0 && main == 1 {
					a.DurationMS = ms
					a.DurationSource = firstNonEmptyStr(result.DurationSource, "provider")
				} else if ms := durationMS(meta.Duration); ms > 0 {
					a.DurationMS = ms
					a.DurationSource = "request"
				}
			}
		case "cover":
		case "last_frame":
			if last == 0 {
				last = i + 1
			}
		default:
			return false
		}
		if a.PrimaryOrdinal > main {
			return false
		}
		if !s.resolveArtifact(ctx, t, a, allowPrivate) {
			return false
		}
	}
	if t.dashScopeImage() && (main != len(artifacts) || int64(main) != result.CompletionTokens || int64(main) > t.EstTokens || artifacts[0].DashScope == nil) {
		return false
	}
	if main < max(1, meta.ExpectedOutputs) || meta.ReturnLastFrame && last == 0 {
		return false
	}
	result.Artifacts = artifacts
	result.ResultURL = artifactPath(t.TaskID, 1)
	result.ResultRef, result.LastFrameURL = "", ""
	if last != 0 {
		result.LastFrameURL = artifactPath(t.TaskID, last)
	}
	return true
}

func (s *Service) sealArtifact(a Artifact) (string, error) {
	b, err := json.Marshal(a)
	if err != nil {
		return "", err
	}
	return s.Keyring.Encrypt(string(b))
}
func (s *Service) persistArtifacts(tx *gorm.DB, t *Task, r *taskRun, items []Artifact, visibility string) error {
	if len(items) == 0 {
		return errUnavailable
	}
	rows := make([]taskArtifact, 0, len(items))
	for i, a := range items {
		enc, err := s.sealArtifact(a)
		if err != nil {
			return err
		}
		view := ArtifactView{Ordinal: i + 1, PrimaryOrdinal: a.PrimaryOrdinal, Kind: a.Kind, State: "reference_ready", MediaType: a.MediaType, Resolution: a.Resolution,
			DurationMS: a.DurationMS, DurationSource: firstNonEmptyStr(a.DurationSource, "unknown"), ExpiresAt: a.ExpiresAt}
		if a.Kind == "text" {
			view.ByteSize = int64(len(a.Text))
			view.MediaType = "text/plain"
		}
		rows = append(rows, taskArtifact{TaskID: t.TaskID, Stage: r.Stage, OrgID: t.OrgID, ParentID: r.ParentID, Visibility: visibility, ReferenceEnc: enc, ArtifactView: view})
	}
	return tx.Create(&rows).Error
}

func (s *Service) customerArtifacts(ctx context.Context, t *Task) *gorm.DB {
	return s.DB.WithContext(ctx).Model(&taskArtifact{}).Where("task_id=? AND org_id=? AND stage=? AND visibility='customer'", t.TaskID, t.OrgID, t.Stage)
}

func (t *Task) applyArtifactPolicy(disabled bool) {
	t.hideArtifacts = disabled
	if disabled && t.Status == StatusSucceeded {
		t.ResultURL = "/v1/videos/" + t.TaskID + "/content"
	}
}

// GET, idempotent replay and customer delivery must all present the same
// authorized artifacts under the current rollback switch, even for old runs.
// A dispatch intent can outlive the provider receipt when the database
// disappears just after acceptance. Replaying the same key or reading a list
// must not undo a previously returned "confirming" response. Only project
// the customer copy. Keep r.Phase, leases and version checks authoritative.
func (t *Task) projectUnboundPhase() {
	if t.Phase == phaseDispatching && t.UpstreamTaskID == "" && !t.isMJUpload() && (t.Status == StatusQueued || t.Status == StatusRunning) {
		t.Phase, t.ReasonCode = phaseConfirming, "acceptance_unknown"
	}
}

func (s *Service) loadCustomerView(ctx context.Context, t *Task, cfg *mediaPolicy) error {
	if t.WorkflowVersion != 2 {
		return nil
	}
	t.projectUnboundPhase()
	if cfg == nil {
		if t.Status != StatusSucceeded {
			return nil
		}
		policy, err := s.policy(ctx)
		if err != nil {
			return err
		}
		cfg = &policy
	}
	t.applyArtifactPolicy(cfg.DisableArtifactAPI)
	if t.Status != StatusSucceeded {
		return nil
	}
	return s.loadArtifactViews(ctx, t)
}

// The IDs are taken from the already-authorized page, never directly from
// task_ids. Restrict all rows to the same organization, stage and visibility.
func (s *Service) loadListArtifacts(ctx context.Context, orgID uint64, tasks []Task) error {
	ids := make([]string, 0, len(tasks))
	byID := make(map[string]*Task)
	for i := range tasks {
		t := &tasks[i]
		if t.WorkflowVersion != 2 {
			t.restoreLegacyPhase()
			continue
		}
		if t.OrgID == orgID {
			ids = append(ids, t.TaskID)
			byID[t.TaskID] = t
		}
	}
	if len(ids) == 0 {
		return nil
	}
	cfg, err := s.policy(ctx)
	if err != nil {
		return err
	}
	var runs []taskRun
	if err := s.DB.WithContext(ctx).Select("task_id,org_id,api_key_id,phase,revision,stage,next_due,reason_code").
		Where("org_id=? AND task_id IN ?", orgID, ids).Find(&runs).Error; err != nil {
		return err
	}
	if len(runs) != len(ids) {
		return errUnavailable
	}
	ids = ids[:0]
	for i := range runs {
		r := &runs[i]
		t := byID[r.TaskID]
		if t == nil || t.APIKeyID != r.APIKeyID {
			return errUnavailable
		}
		t.attachRun(r)
		t.projectUnboundPhase()
		t.applyArtifactPolicy(cfg.DisableArtifactAPI)
		if t.Status == StatusSucceeded {
			ids = append(ids, t.TaskID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	var rows []struct {
		TaskID string
		ArtifactView
	}
	if err := s.DB.WithContext(ctx).Raw(`SELECT a.task_id,a.ordinal,a.primary_ordinal,a.kind,a.duration_ms,a.duration_source
		FROM task_artifacts a JOIN task_runs r ON r.task_id=a.task_id AND r.stage=a.stage AND r.org_id=a.org_id
		WHERE a.org_id=? AND a.task_id IN ? AND a.visibility='customer' ORDER BY a.task_id,a.ordinal`, orgID, ids).Scan(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		t := byID[row.TaskID]
		row.URL = artifactPath(t.TaskID, row.Ordinal)
		t.Artifacts = append(t.Artifacts, row.ArtifactView)
	}
	return nil
}

func (s *Service) loadArtifactViews(ctx context.Context, t *Task) error {
	err := s.customerArtifacts(ctx, t).Order("ordinal").Find(&t.Artifacts).Error
	if err != nil {
		return err
	}
	for i := range t.Artifacts {
		t.Artifacts[i].URL = artifactPath(t.TaskID, t.Artifacts[i].Ordinal)
	}
	if t.dashScopeImage() && !t.hideArtifacts {
		return s.loadDashScopeImages(ctx, t)
	}
	return nil
}
func (s *Service) loadArtifact(ctx context.Context, t *Task, ordinal int) (taskArtifact, Artifact, error) {
	var row taskArtifact
	var a Artifact
	if t.Status != StatusSucceeded || t.WorkflowVersion != 2 || ordinal < 1 {
		return row, a, gorm.ErrRecordNotFound
	}
	if err := s.customerArtifacts(ctx, t).Where("ordinal=?", ordinal).Take(&row).Error; err != nil {
		return row, a, err
	}
	a, err := s.decodeArtifact(row)
	return row, a, err
}

func (s *Service) decodeArtifact(row taskArtifact) (Artifact, error) {
	var a Artifact
	raw, err := s.Keyring.Decrypt(row.ReferenceEnc)
	if err != nil || json.Unmarshal([]byte(raw), &a) != nil || a.Kind != row.Kind || a.PrimaryOrdinal != row.PrimaryOrdinal {
		return Artifact{}, errUnavailable
	}
	return a, nil
}
func (s *Service) refreshArtifact(ctx context.Context, t *Task, old taskArtifact, a Artifact) (Artifact, error) {
	cm := parseTaskRequestMeta(t.RequestMetaJSON).Cascade
	enhanced := cm != nil && !cm.SkipS2 && t.Stage == 2
	if !enhanced && a.Ref != "" && a.URL != "" {
		a.URL = ""
		if !s.resolveArtifact(ctx, t, &a, relay.AllowPrivateFromDB(s.DB.WithContext(ctx))) {
			return Artifact{}, errUnavailable
		}
	} else {
		qr, _, _ := s.readRemote(ctx, t, nil)
		if qr.Status != StatusSucceeded || enhanced && checkEnhancement(cm, qr) != deliveryReady ||
			!s.prepareArtifacts(ctx, t, &qr) || len(qr.Artifacts) != len(t.Artifacts) || old.Ordinal > len(qr.Artifacts) {
			return Artifact{}, errUnavailable
		}
		replacement, err := s.matchRefreshedArtifact(ctx, t, old.Ordinal, a, qr.Artifacts)
		if err != nil {
			return Artifact{}, err
		}
		// Only the locator is renewable. Keep the original public ordinal,
		// parent link, duration and all other immutable metadata.
		a.URL, a.Ref, a.ExpiresAt = replacement.URL, replacement.Ref, replacement.ExpiresAt
	}
	enc, err := s.sealArtifact(a)
	if err != nil {
		return Artifact{}, err
	}
	res := s.customerArtifacts(ctx, t).Where("ordinal=? AND kind=? AND reference_enc=?", old.Ordinal, old.Kind, old.ReferenceEnc).
		Updates(map[string]any{"reference_enc": enc, "expires_at": a.ExpiresAt})
	if res.Error != nil {
		return Artifact{}, res.Error
	}
	if res.RowsAffected == 0 {
		_, fresh, err := s.loadArtifact(ctx, t, old.Ordinal)
		return fresh, err
	}
	return a, nil
}

func taskLookupError(c *gin.Context, err error) {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		taskErr(c, 404, "task not found")
		return
	}
	denyUnavailable(c)
}
