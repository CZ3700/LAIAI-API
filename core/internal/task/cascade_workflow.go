package task

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/idgen"
	"github.com/laiai/laiai-next/core/internal/relay"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Caller already owns the channel row lock. The slot survives a channel
// change to the enhancer and is released by the terminal transition.
func reserveCascadeSlot(tx *gorm.DB, t *Task, ch *relay.Channel, fwd *forward.ResolvedForward, cm *cascadeTaskMeta) error {
	if cm == nil || cm.MaxConcurrent == 0 {
		return nil
	}
	if fwd == nil || fwd.EID == "" || cm.Version != 2 || t.run == nil {
		return errUnavailable
	}
	scope := fmt.Sprintf("%d/%d/%s/%s/%s", ch.ID, ch.SelectedConfigID, fwd.EID, cm.TargetResolution, cm.Ratio)
	bucket := digest(scope)
	var active int64
	if err := tx.Model(&taskRun{}).Where("cascade_bucket=? AND phase<>'terminal' AND task_id<>?", bucket, t.TaskID).Count(&active).Error; err != nil {
		return errUnavailable
	}
	if active >= int64(cm.MaxConcurrent) {
		return ErrConcurrencyLimit
	}
	t.run.CascadeBucket = bucket
	return nil
}

func (t *Task) dispatchModel() string {
	if t.Stage == 2 {
		if cm := parseTaskRequestMeta(t.RequestMetaJSON).Cascade; cm != nil {
			return cm.S2Model
		}
	}
	return t.Model
}

func (s *Service) matchesSnapshot(encoded string, ch *relay.Channel, credential string) bool {
	_, ok := s.matchedSnapshot(encoded, ch, credential)
	return ok
}

func (s *Service) matchedSnapshot(encoded string, ch *relay.Channel, credential string) (routeSnapshot, bool) {
	raw, err := s.Keyring.Decrypt(encoded)
	var snap routeSnapshot
	if err != nil || json.Unmarshal([]byte(raw), &snap) != nil || snap.AdapterVersion != "media-v2" ||
		snap.BaseHash != digest(ch.BaseURL) || snap.CredentialHash != digest(credential) {
		return routeSnapshot{}, false
	}
	return snap, true
}

// Resolve both routes before the first remote creation. A later policy edit
// may stop new jobs but cannot switch the account of a pending stage.
func (s *Service) pinEnhancer(ctx context.Context, key *identity.APIKey, cm *cascadeTaskMeta, policy mediaPolicy, base string) error {
	if cm == nil || cm.SkipS2 {
		return nil
	}
	if policy.PauseEnhancement || cm.Engine != "volc" || cm.S2Model == "" || cm.ShortEdgePX <= 0 {
		return errUnavailable
	}
	ch, err := s.pickTaskChannel(ctx, key, cm.S2Model, 0, nil, nil, nil)
	if err != nil || ch.Provider != "volcengine_media_enhance" {
		return errUnavailable
	}
	id, enc, ok := s.credentialForDispatch(ctx, ch, key.OrgID, 0, cm.S2Model)
	if !ok {
		return errPinnedCredential
	}
	credential, err := s.openTaskCredential(ch, id, enc)
	if err != nil || s.validateDispatchCredential(ctx, ch, key.OrgID, id, cm.S2Model, enc) != nil {
		return errPinnedCredential
	}
	cm.S2ChannelID, cm.S2ConfigID, cm.S2CredentialID = ch.ID, ch.SelectedConfigID, id
	cm.S2RouteEnc, _, err = s.snapshotRoute(ch, buildCascadeS2Forward(cm), accountScope(policy, ch, credential), credential)
	if err != nil {
		return errUnavailable
	}
	if base != "" && isPublicCallbackBaseURL(base) {
		cm.S2CallbackBaseEnc, err = s.Keyring.Encrypt(base)
		if err != nil {
			return errUnavailable
		}
	}
	return nil
}

// Stage one commits only private artifacts and a durable stage-two reservation.
// Neither a callback nor the first worker sends a second POST inline.
func (s *Service) storeDraft(ctx context.Context, t *Task, meta *taskRequestMeta, result QueryResult) error {
	cm := meta.Cascade
	if cm.S2RouteEnc == "" || cm.S2ChannelID == 0 || cm.Engine != "volc" || len(result.Artifacts) == 0 || result.Artifacts[0].URL == "" {
		return errUnavailable
	}
	cm.Stage, cm.S1CompletionTokens = 2, result.CompletionTokens
	encoded, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		run, err := lockRun(tx, t, t.owned)
		if err != nil {
			return err
		}
		if run.Stage != 1 || run.Phase == phaseCancelPending || t.UpstreamTaskID == "" {
			return errStaleRun
		}
		var step taskStep
		if err := stepQuery(tx, run).Clauses(clause.Locking{Strength: "UPDATE"}).Where("confirmation='accepted' AND upstream_id=?", t.UpstreamTaskID).Take(&step).Error; err != nil {
			return err
		}
		if err := s.persistArtifacts(tx, t, run, result.Artifacts, "internal"); err != nil {
			return err
		}
		if err := updateActiveTask(tx, t, map[string]any{"request_meta_json": string(encoded), "upstream_task_id": "", "status": StatusRunning,
			"started_at": gorm.Expr("coalesce(started_at,clock_timestamp())")}); err != nil {
			return err
		}
		updates := clearLease()
		updates["stage"], updates["attempt"], updates["poll_count"] = 2, 0, 0
		updates["unknown_status_count"] = 0
		limit := gorm.Expr("LEAST(deadline,transaction_timestamp()+?*interval '1 minute')", cm.S2TimeoutMins)
		updates["deadline"], updates["bind_deadline"] = limit, limit
		if err := advanceRun(tx, run, phaseReserved, "enhancement_pending", updates); err != nil {
			return err
		}
		return acceptReceipt(tx, t.receipt, "applied")
	})
	if err == nil {
		s.Wake()
	}
	return err
}
func updateActiveTask(tx *gorm.DB, t *Task, updates map[string]any) error {
	return requireChange(tx.Model(&Task{}).Where("id=? AND workflow_version=2 AND status IN ? AND upstream_task_id=?",
		t.ID, []string{StatusQueued, StatusRunning}, t.UpstreamTaskID).Updates(updates))
}

func (s *Service) enhancementInput(ctx context.Context, t *Task, cm *cascadeTaskMeta, dispatch string) (SubmitInput, error) {
	var row taskArtifact
	if err := s.DB.WithContext(ctx).Where("task_id=? AND org_id=? AND stage=1 AND visibility='internal' AND ordinal=1 AND kind='video'", t.TaskID, t.OrgID).Take(&row).Error; err != nil {
		return SubmitInput{}, err
	}
	raw, err := s.Keyring.Decrypt(row.ReferenceEnc)
	var draft Artifact
	if err != nil || json.Unmarshal([]byte(raw), &draft) != nil || draft.URL == "" {
		return SubmitInput{}, errUnavailable
	}
	params := map[string]any{"video_url": draft.URL, "mode": cm.EnhanceMode, "scene": cm.EnhanceScene, "resolution": cm.TargetResolution}
	if cm.FPS > 0 {
		params["fps"] = cm.FPS
	}
	if cm.S2CallbackBaseEnc != "" {
		base, err := s.Keyring.Decrypt(cm.S2CallbackBaseEnc)
		if err != nil {
			return SubmitInput{}, err
		}
		sid := parseTaskRequestMeta(t.RequestMetaJSON).SafetyIdentifier
		if callback := s.callbackURL(base, t, sid, dispatch); callback != "" {
			params["callback_url"], params["safety_identifier"] = callback, sid
		}
	}
	return SubmitInput{Model: cm.S2Model, Params: params, RawBody: params}, nil
}

func (s *Service) runEnhancement(ctx context.Context, t *Task) {
	cm := parseTaskRequestMeta(t.RequestMetaJSON).Cascade
	if cm == nil || cm.Stage != 2 || cm.Engine != "volc" || cm.S2RouteEnc == "" || t.run.Attempt >= maxSubmitAttempts {
		t.terminalReason = "enhancement_unavailable"
		s.settleFailure(t, t.terminalReason, false)
		return
	}
	// Reconstruct only the pinned enhancer. The stored task still points to
	// stage one until the stage-two intent and the route move commit together.
	next := *t
	run := *t.run
	run.RouteEnc = cm.S2RouteEnc
	next.run = &run
	next.Provider = "volcengine_media_enhance"
	next.ChannelID, next.ChannelConfigID, next.CredentialID = cm.S2ChannelID, cm.S2ConfigID, cm.S2CredentialID
	ch, id, key, enc, err := s.continuationChannel(ctx, &next)
	if err != nil {
		_ = s.finishPoll(ctx, t, QueryResult{}, 0, "credential_unavailable")
		return
	}
	fwd, err := s.fixedRoute(&next, ch)
	if err != nil || fwd == nil || fwd.TargetType != "volcengine_media_enhance" {
		_ = s.finishPoll(ctx, t, QueryResult{}, 0, "route_unavailable")
		return
	}
	dispatch := idgen.NewTaskLogID()
	in, err := s.enhancementInput(ctx, t, cm, dispatch)
	if err != nil {
		_ = s.finishPoll(ctx, t, QueryResult{}, 0, "draft_unavailable")
		return
	}
	ad := volcMediaEnhanceTask{}
	req, err := buildTaskSubmitRequest(ctx, ad, ch, fwd, key, in)
	if err != nil {
		t.terminalReason = "enhancement_invalid"
		s.settleFailure(t, t.terminalReason, false)
		return
	}
	_, sendErr, mayRetry := s.dispatchCreate(ctx, t, ch, ad, fwd, req, mediaPolicy{}, id, key, enc, t.BillingDetail, dispatch, t.run.Attempt)
	if mayRetry || errors.Is(sendErr, ErrConcurrencyLimit) {
		_ = s.finishPoll(ctx, t, QueryResult{}, 0, "enhancement_waiting")
	}
}

// This lock precedes the task/run locks. A full enhancer has no dispatch intent.
func lockEnhanceCapacity(tx *gorm.DB, ch *relay.Channel, t *Task) error {
	var current relay.Channel
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND status=1", ch.ID).Take(&current).Error; err != nil {
		return errUnavailable
	}
	limit := current.MaxConcurrentTasks
	if limit <= 0 {
		limit = 3
	}
	var n int64
	if err := tx.Model(&Task{}).Where("channel_id=? AND status IN ? AND id<>?", ch.ID, []string{StatusRunning, StatusQueued}, t.ID).Count(&n).Error; err != nil {
		return errUnavailable
	}
	if n >= int64(limit) {
		return ErrConcurrencyLimit
	}
	return nil
}

func resultDimensions(resolution string) (edge int, ratio string) {
	value := strings.ToLower(strings.TrimSpace(resolution))
	if px := forward.ResolutionPixels(value); px > 0 {
		return px, ""
	}
	w, h, ok := strings.Cut(value, "x")
	if !ok {
		return 0, ""
	}
	width, errW := strconv.ParseUint(w, 10, 16)
	height, errH := strconv.ParseUint(h, 10, 16)
	if errW != nil || errH != nil || width == 0 || height == 0 {
		return 0, ""
	}
	return int(min(width, height)), forward.CascadeRatio(w + ":" + h)
}

// A refresh must meet the original delivery contract, including metadata
// that cannot be recovered from the signed URL itself. Missing specifications
// can be polled again, while contradictory specifications fail delivery.
type deliveryCheck int

const (
	deliveryReady deliveryCheck = iota
	deliveryMissing
	deliveryMismatch
)

func checkEnhancement(cm *cascadeTaskMeta, result QueryResult) deliveryCheck {
	edge, ratio := resultDimensions(result.Resolution)
	expected := forward.CascadeRatio(cm.Ratio)
	reported := forward.CascadeRatio(result.Ratio)
	if ratio == "" {
		ratio = reported
	}
	if edge == 0 || cm.FPS > 0 && result.FramesPerSecond <= 0 || expected != "" && ratio == "" {
		return deliveryMissing
	}
	if edge != cm.ShortEdgePX || expected != "" && ratio != expected || reported != "" && reported != ratio || cm.FPS > 0 && float64(cm.FPS) != result.FramesPerSecond {
		return deliveryMismatch
	}
	return deliveryReady
}

// Both authenticated callbacks and fenced polls enter the same resolver.
func (s *Service) applySuccess(ctx context.Context, t *Task, result QueryResult) (bool, error) {
	meta := parseTaskRequestMeta(t.RequestMetaJSON)
	cm := meta.Cascade
	if cm != nil && !cm.SkipS2 && t.Stage == 2 {
		switch checkEnhancement(cm, result) {
		case deliveryMissing:
			return false, nil
		case deliveryMismatch:
			t.terminalReason = "delivery_spec_mismatch"
			s.settleFailure(t, t.terminalReason, false)
			return true, t.transitionErr
		}
		result.CompletionTokens = scaleTokensByMul(cm.S1CompletionTokens, cm.ResMul)
	}
	ready := s.prepareArtifacts(ctx, t, &result)
	draft := cm != nil && !cm.SkipS2 && t.Stage == 1
	if draft && t.Phase == phaseCancelPending {
		// The vendor completed the draft. Only the still-local enhancement is
		// cancelled. Retain the accepted draft as private evidence, never as
		// a fallback delivery or a reservation that could be dispatched.
		if !ready {
			result.Artifacts = nil
		}
		t.terminalReason = "enhancement_cancelled_before_dispatch"
		s.settleTerminalRelease(t, StatusCancelled, "enhancement cancelled before dispatch", false, 499, result)
		return true, t.transitionErr
	}
	if !ready {
		return false, nil
	}
	if draft {
		return true, s.storeDraft(ctx, t, meta, result)
	}
	s.settleSuccess(t, result)
	return true, t.transitionErr
}
