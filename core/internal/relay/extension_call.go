package relay

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/laiai/laiai-next/core/internal/adapterhost"
	"github.com/laiai/laiai-next/core/internal/forward"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type extensionReference struct {
	OrgID        uint64
	APIKeyID     uint64
	RefHash      string
	RefKind      string
	Digest       string
	ChannelID    uint64
	ConfigID     uint64
	Model        string
	ScopeHash    string
	AccountHash  string
	CredentialID uint64
	ExpiresAt    int64
}

func (extensionReference) TableName() string { return "adapter_references" }

func extensionReferenceHash(reference string) string {
	hash := sha256.Sum256([]byte(reference))
	return hex.EncodeToString(hash[:])
}

func (s *ExtensionStore) activeReference(ctx context.Context, orgID, keyID uint64, kind, id string) (*extensionReference, error) {
	if kind == "session" && id == "" {
		return nil, nil
	}
	if s == nil || s.db == nil || ctx.Err() != nil {
		return nil, ErrAdapterUnavailable
	}
	tx := s.db.WithContext(ctx)
	if tx.Dialector.Name() == "sqlite" && !tx.Migrator().HasTable(&extensionReference{}) {
		return nil, nil
	}
	ref := extensionReference{OrgID: orgID, APIKeyID: keyID, RefKind: kind, RefHash: extensionReferenceHash(id)}
	query := ref.query(tx)
	if kind == "session" {
		query = query.Where("expires_at > ?", s.now().Unix())
	}
	var found extensionReference
	res := query.Limit(1).Find(&found)
	if res.Error != nil {
		return nil, ErrAdapterUnavailable
	}
	if res.RowsAffected == 0 {
		return nil, nil
	}
	return &found, nil
}

const builtinTaskAvailable = `NOT EXISTS (
	SELECT 1 FROM adapter_references WHERE org_id=$1 AND api_key_id=$2 AND ref_kind='task' AND ref_hash=$3
)`

// Native routing checks ownership even when there are no trusted publishers.
func (s *ExtensionStore) AcceptsBuiltinTask(ctx context.Context, orgID, keyID uint64, taskID string) bool {
	if s == nil || s.db == nil || s.db.Error != nil || s.db.DryRun || ctx.Err() != nil {
		return false
	}
	if s.db.Dialector.Name() == "postgres" {
		// A task reference is permanent. Test existence on the primary for
		// every continuation, without materializing the adapter record.
		var free bool
		row := s.db.Statement.ConnPool.QueryRowContext(ctx, "SELECT "+builtinTaskAvailable, orgID, keyID, extensionReferenceHash(taskID))
		return row != nil && row.Scan(&free) == nil && free
	}
	prior, err := s.activeReference(ctx, orgID, keyID, "task", taskID)
	return err == nil && prior == nil
}

func (r extensionReference) query(tx *gorm.DB) *gorm.DB {
	return tx.Where("org_id = ? AND api_key_id = ? AND ref_kind = ? AND ref_hash = ?", r.OrgID, r.APIKeyID, r.RefKind, r.RefHash)
}

// ExtensionCall is scoped to a single authenticated request. A persistent
// reference contains no messages, upstream IDs, raw client session IDs or
// executable bytes. A download reuses the original task reference.
type ExtensionCall struct {
	store                   *ExtensionStore
	adapter                 *compiledAdapter
	ref                     extensionReference
	pinned, held, transient bool
	worker                  *adapterhost.Session
	chunks                  *textStream
	sequence                uint64
}

func (s *ExtensionStore) Pin(ctx context.Context, snapshot *ExtensionSnapshot, ch *Channel, orgID, keyID uint64, model, operation, reference string, stream, continuation bool) (*ExtensionCall, error) {
	if s == nil || len(s.keys) == 0 || !validExtensionConfig(ch) || orgID == 0 || keyID == 0 || len(reference) > 512 || ch.OwnerOrgID != 0 && ch.OwnerOrgID != orgID {
		return nil, ErrAdapterUnavailable
	}
	now := s.now()
	kind, ttl := "session", 24*time.Hour
	transient := false
	switch operation {
	case "chat.text":
		if reference == "" {
			reference, kind, ttl, transient = rand.Text(), "request", time.Hour, true
			if stream {
				kind = "sse"
			}
		}
	case "video.task":
		if reference == "" || stream {
			return nil, ErrAdapterUnavailable
		}
		kind, ttl = "task", 30*24*time.Hour
	default:
		return nil, ErrAdapterUnavailable
	}
	ref := extensionReference{OrgID: orgID, APIKeyID: keyID, RefKind: kind, RefHash: extensionReferenceHash(reference), ChannelID: ch.ID,
		ConfigID: ch.SelectedConfigID, Model: model, ScopeHash: extensionScopeHash(ch, model), ExpiresAt: now.Add(ttl).Unix()}
	db := s.db.WithContext(ctx)
	var prior extensionReference
	pinned := false
	if !transient {
		err := ref.query(db).Take(&prior).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAdapterUnavailable
		}
		if err == nil && prior.ExpiresAt <= now.Unix() && kind == "session" && !continuation {
			// The caller is starting a new session with a reused client ID.
			// Never repin a task or an explicit continuation after expiry.
			if err := ref.query(db).Where("expires_at <= ?", now.Unix()).Delete(&extensionReference{}).Error; err != nil {
				return nil, ErrAdapterUnavailable
			}
		} else if err == nil {
			if prior.ExpiresAt <= now.Unix() || prior.ChannelID != ref.ChannelID || prior.ConfigID != ref.ConfigID || prior.Model != ref.Model || prior.ScopeHash != ref.ScopeHash {
				return nil, ErrAdapterUnavailable
			}
			ref.Digest, ref.CredentialID, ref.AccountHash, pinned = prior.Digest, prior.CredentialID, prior.AccountHash, true
		}
	}
	if !pinned {
		if continuation {
			return nil, ErrAdapterUnavailable
		}
		if snapshot == nil && ch.routeView != nil {
			snapshot = ch.routeView.extensions
		}
		if snapshot == nil {
			var err error
			snapshot, err = s.snapshot(db)
			if err != nil {
				return nil, ErrAdapterUnavailable
			}
		}
		target := extensionTarget{ExtensionScope: ExtensionScope{OrgID: orgID, ChannelID: ch.ID, ConfigID: ch.SelectedConfigID, Model: model}, Operation: operation}
		binding, ok := snapshot.bindings[target]
		if !ok {
			return nil, ErrAdapterUnavailable
		}
		// A stale local cache is not authority to begin a new session on
		// a withdrawn version. Existing references above intentionally bypass
		// this check, including when a stream outlives a route revision.
		var live int64
		if target.query(db.Model(&ExtensionBinding{})).
			Where("revision=? AND digest=? AND previous_digest=? AND rollout_bps=?", binding.Revision, binding.Digest, binding.PreviousDigest, binding.RolloutBPS).
			Count(&live).Error != nil || live != 1 {
			return nil, ErrAdapterConflict
		}
		route, ok := snapshot.route(s, target, ch.Provider)
		if !ok {
			return nil, ErrAdapterUnavailable
		}
		ref.Digest = route.digest
	}
	_, ad, err := s.load(db, ref.Digest, true)
	if err != nil || ad.manifest.Provider != ch.Provider || ad.manifest.Operation != operation || stream && !ad.manifest.Features.Stream {
		return nil, ErrAdapterUnavailable
	}
	return &ExtensionCall{adapter: ad, store: s, ref: ref, pinned: pinned, transient: transient}, nil
}

// A slot ID is reusable. Account identity must survive legitimate managed
// rotation, but must change on replacement, transfer or loss of management.
func adapterAccount(db *gorm.DB, ch *Channel, id uint64, selected string) (string, error) {
	manager := NewCredentialManager(db, nil)
	target := credentialTarget(ch, id)
	lease, managed, err := loadLease(db, target)
	if err != nil {
		return "", ErrAdapterUnavailable
	}
	source, enc, err := manager.dispatchSource(db, ch, id)
	if err != nil || enc == "" || credentialScope(source) != leaseScope(ch) {
		return "", ErrAdapterUnavailable
	}
	if !managed {
		if selected != "" && selected != enc {
			return "", ErrAdapterUnavailable
		}
		return protocolDigest("adapter-key-v1", target, enc), nil
	}
	if lease.CredentialEnc != enc || lease.Provider != ch.Provider || lease.ScopeHash != leaseScope(ch) || lease.AccountRef == "" {
		return "", ErrAdapterUnavailable
	}
	if selected != "" && selected != enc {
		now, err := manager.clock(db)
		if err != nil || lease.PreviousEnc != selected || lease.PreviousUntil <= now {
			return "", ErrAdapterUnavailable
		}
	}
	return protocolDigest("adapter-account-v1", target, lease.Provider, lease.Kind, lease.Project, lease.AccountRef), nil
}

func (e *ExtensionCall) Check(ctx context.Context, ch *Channel, credID uint64) error {
	return e.check(ctx, ch, credID, "")
}

func (e *ExtensionCall) check(ctx context.Context, ch *Channel, credID uint64, selected string) error {
	scope := ExtensionScope{OrgID: e.ref.OrgID, ChannelID: e.ref.ChannelID, ConfigID: e.ref.ConfigID, Model: e.ref.Model}
	db := e.store.db.WithContext(ctx)
	current, err := loadExtensionChannel(db, scope)
	if err != nil || ch == nil {
		return ErrAdapterUnavailable
	}
	// Re-read channel authority, but keep the catalog generation selected
	// by this call. A later alias publication cannot retarget an in-flight job.
	current.routeView, current.taskDeployment = ch.routeView, ch.taskDeployment
	if e.ref.ChannelID != ch.ID || e.ref.ConfigID != ch.SelectedConfigID || e.ref.ScopeHash != extensionScopeHash(ch, e.ref.Model) || e.ref.ScopeHash != extensionScopeHash(current, e.ref.Model) ||
		(e.pinned || e.held) && e.ref.CredentialID != credID {
		return ErrAdapterUnavailable
	}
	if _, ad, err := e.store.load(db, e.ref.Digest, true); err != nil || ad.manifest.Provider != current.Provider {
		return ErrAdapterUnavailable
	}
	account, err := adapterAccount(db, ch, credID, selected)
	if err != nil || (e.pinned || e.held) && e.ref.AccountHash != account {
		return ErrAdapterUnavailable
	}
	if !e.held {
		e.ref.AccountHash = account
		e.ref.CredentialID = credID
		if !e.pinned {
			res := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&e.ref)
			if res.Error != nil {
				return ErrAdapterUnavailable
			}
			if res.RowsAffected == 0 {
				e.pinned = true
			}
		}
		if e.pinned {
			res := e.ref.query(db.Model(&extensionReference{})).
				Where("account_hash = ? AND digest = ? AND credential_id = ? AND scope_hash = ? AND model = ? AND channel_id = ? AND config_id = ? AND expires_at > ?", e.ref.AccountHash, e.ref.Digest, credID, e.ref.ScopeHash, e.ref.Model, ch.ID, ch.SelectedConfigID, e.store.now().Unix()).
				Update("expires_at", e.ref.ExpiresAt)
			if res.Error != nil || res.RowsAffected != 1 {
				return ErrAdapterConflict
			}
		}
		e.held = true
	}
	return nil
}

func (e *ExtensionCall) CredentialID() uint64 { return e.ref.CredentialID }

func (e *ExtensionCall) Close() {
	e.closeWorker()
	if e.held && e.transient {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		e.ref.query(e.store.db.WithContext(ctx)).Where("digest = ?", e.ref.Digest).Delete(&extensionReference{})
	}
}

func (e *ExtensionCall) transform(ctx context.Context, method string, data map[string]any) (map[string]any, error) {
	if e.adapter.manifest.Driver == "mapping" {
		return data, nil
	}
	if e.worker == nil {
		worker, err := adapterhost.Open(ctx, e.store.worker, e.adapter.script, e.adapter.digest, e.adapter.manifest.Operation)
		if err != nil {
			return nil, err
		}
		e.worker = worker
	}
	seq := uint64(0)
	if method == "decodeEvent" {
		e.sequence++
		seq = e.sequence
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, ErrAdapterOutput
	}
	out, err := e.worker.Call(ctx, method, seq, raw)
	if err != nil {
		return nil, err
	}
	var result map[string]any
	if forward.DecodeAdapterJSON(out, &result) != nil {
		return nil, ErrAdapterOutput
	}
	return result, nil
}

func chatMessages(v any) bool {
	messages, ok := v.([]any)
	if !ok || len(messages) == 0 {
		return false
	}
	for _, value := range messages {
		msg, ok := value.(map[string]any)
		if !ok || len(msg) != 2 {
			return false
		}
		if _, ok := msg["content"].(string); !ok {
			return false
		}
		switch msg["role"] {
		case "user", "assistant", "system", "developer":
		default:
			return false
		}
	}
	return true
}

// Project the same input at candidate selection and dispatch. Mapping is
// declarative and bounded. No worker is started for an unselected route.
func projectExtensionInput(plan *forward.Mapping, operation string, input map[string]any) (map[string]any, error) {
	model, ok := input["model"].(string)
	if !ok || model == "" {
		return nil, forward.ErrMapping
	}
	for key, v := range input {
		if key == "stream" && v == false {
			continue
		}
		if !plan.Accepts(key) {
			return nil, forward.ErrMapping
		}
	}
	if operation == "chat.text" {
		if !chatMessages(input["messages"]) {
			return nil, forward.ErrMapping
		}
		for _, k := range []string{"tools", "tool_choice", "functions", "function_call", "previous_response_id", "input_audio", "audio", "images"} {
			if _, exists := input[k]; exists {
				return nil, forward.ErrMapping
			}
		}
	}
	return plan.Apply(input)
}

func (e *ExtensionCall) encode(ctx context.Context, input map[string]any) ([]byte, error) {
	plan := e.adapter.input
	model, _ := input["model"].(string)
	mapped, err := projectExtensionInput(plan, e.adapter.manifest.Operation, input)
	if err != nil {
		return nil, err
	}
	encoded, err := e.transform(ctx, "encode", mapped)
	if err != nil {
		return nil, err
	}
	if err = plan.CheckEncoded(mapped, encoded); err != nil {
		return nil, ErrAdapterOutput
	}
	if output, ok := plan.EncodedValue(encoded, "model"); !ok || output != model {
		return nil, ErrAdapterOutput
	}
	if e.adapter.manifest.Operation == "chat.text" {
		if data, ok := plan.EncodedValue(encoded, "messages"); !ok || !chatMessages(data) {
			return nil, ErrAdapterOutput
		}
	}
	raw, err := json.Marshal(encoded)
	if err != nil || len(raw) > forward.MaxAdapterMetadata {
		return nil, ErrAdapterOutput
	}
	return raw, nil
}

func (e *ExtensionCall) decode(ctx context.Context, method string, raw []byte) (map[string]any, error) {
	var source map[string]any
	if forward.DecodeAdapterJSON(raw, &source) != nil {
		return nil, ErrAdapterOutput
	}
	if failure, ok := source["error"]; ok && failure != nil {
		return nil, errUpstreamReported
	}
	if e.adapter.singleChoice {
		var err error
		switch {
		case method == "decode":
			source, err = singleTextChoice(source)
		case method == "decodeEvent" && e.adapter.manifest.Features.Stream:
			if e.chunks == nil {
				e.chunks = &textStream{}
			}
			source, err = e.chunks.project(source)
		default:
			return nil, ErrAdapterOutput
		}
		if err != nil {
			return nil, err
		}
	}
	projected, err := e.adapter.output.Apply(source)
	if err != nil {
		return nil, ErrAdapterOutput
	}
	decoded, err := e.transform(ctx, method, projected)
	if err != nil {
		return nil, err
	}
	// No plugin may mint task references, determine billable usage, or introduce
	// fields outside the declared response shape.
	if len(projected) != len(decoded) {
		return nil, ErrAdapterOutput
	}
	for k, value := range projected {
		v, ok := decoded[k]
		if !ok {
			return nil, ErrAdapterOutput
		}
		switch k {
		case "text", "finish_reason", "status":
			if _, ok := v.(string); !ok {
				return nil, ErrAdapterOutput
			}
		case "task_id", "result_ref":
			ref, ok := v.(string)
			original, fromWire := e.adapter.output.SourceValue(source, k)
			if !ok || !fromWire || ref != original || ref != value || !forward.ValidAdapterRef(ref) {
				return nil, ErrAdapterOutput
			}
		case "prompt_tokens", "completion_tokens":
			n, ok := v.(json.Number)
			if !ok || value != n {
				return nil, ErrAdapterOutput
			}
			count, e := n.Int64()
			if e != nil || count < 0 || count > 1<<31 {
				return nil, ErrAdapterOutput
			}
		default:
			return nil, ErrAdapterOutput
		}
	}
	if e.adapter.manifest.Operation == "chat.text" {
		switch decoded["finish_reason"] {
		case "stop", "length", "content_filter":
		case "":
			if method != "decodeEvent" {
				return nil, ErrAdapterOutput
			}
		default:
			return nil, ErrAdapterOutput
		}
	} else if status, ok := decoded["status"]; ok {
		switch status {
		case "queued", "running", "failed", "cancelled":
		case "succeeded":
			if decoded["result_ref"] == nil {
				return nil, ErrAdapterOutput
			}
		default:
			return nil, ErrAdapterOutput
		}
	}
	return decoded, nil
}

func (e *ExtensionCall) ErrorCategory(code int) string {
	category := e.adapter.manifest.Errors[strconv.Itoa(code)]
	if category == "" {
		category = "upstream_error"
	}
	return category
}

func (e *ExtensionCall) TaskRequest(ctx context.Context, ch *Channel, credentialID uint64, credential string, action forward.AdapterAction, ref string, input map[string]any) (*http.Request, error) {
	var body []byte
	var err error
	if e.adapter.manifest.Operation != "video.task" {
		return nil, ErrAdapterUnavailable
	}
	if action == forward.AdapterSubmit {
		defer e.closeWorker()
		if !taskContentReferences(input["content"]) {
			return nil, forward.ErrMapping
		}
		body, err = e.encode(ctx, input)
		if err != nil {
			return nil, err
		}
	} else if err = e.store.checkWorker(ctx, e.adapter); err != nil {
		return nil, err
	}
	if err = e.Check(ctx, ch, credentialID); err != nil {
		return nil, err
	}
	return e.adapter.endpoint.Request(ctx, ch.BaseURL, forward.AuthBearer, credential, action, ref, body)
}

func (ad *compiledAdapter) trialModes() []string {
	if ad.manifest.Operation == "video.task" {
		return []string{"decodeTask"}
	}
	if ad.manifest.Features.Stream {
		return []string{"decode", "decodeEvent"}
	}
	return []string{"decode"}
}

func (s *ExtensionStore) synthetic(ctx context.Context, ad *compiledAdapter) (ExtensionTrial, error) {
	proof := ExtensionTrial{Digest: ad.digest, Modes: ad.trialModes()}
	encoded, decoded := sha256.New(), sha256.New()
	// Canonicalize object order and exclude publication metadata. Optional
	// fields, error policies and script changes may be invisible on examples.
	var input, output map[string]any
	if forward.DecodeAdapterJSON(ad.manifest.Input, &input) != nil || forward.DecodeAdapterJSON(ad.manifest.Output, &output) != nil {
		return ExtensionTrial{}, ErrAdapterOutput
	}
	m := ad.manifest
	if err := json.NewEncoder(encoded).Encode([]any{m.Schema, m.Provider, m.Operation, m.Protocol, m.Transport, m.Driver, m.Path, ad.endpoint.PollPath, ad.endpoint.DownloadPath, m.Features, input, sha256.Sum256([]byte(ad.script))}); err != nil {
		return ExtensionTrial{}, err
	}
	if err := json.NewEncoder(decoded).Encode([]any{output, m.Errors}); err != nil {
		return ExtensionTrial{}, err
	}
	for _, method := range proof.Modes {
		for _, text := range []string{"synthetic", ""} {
			body, canonical, err := s.trialPair(ctx, ad, method, text)
			if err != nil {
				return ExtensionTrial{}, err
			}
			encoded.Write(body)
			if err = json.NewEncoder(decoded).Encode(canonical); err != nil {
				return ExtensionTrial{}, err
			}
		}
		// Rejections are classified by the host before any JS can see them.
		call := &ExtensionCall{store: s, adapter: ad}
		if _, err := call.decode(ctx, method, []byte(`{"error":{"code":"rejected"}}`)); !errors.Is(err, errUpstreamReported) {
			return ExtensionTrial{}, ErrAdapterOutput
		}
	}
	proof.Fixtures = len(ad.manifest.Fixtures)
	proof.EncodedHash = fmt.Sprintf("%x", encoded.Sum(nil))
	proof.DecodedHash = fmt.Sprintf("%x", decoded.Sum(nil))
	proof.Passed = true
	return proof, nil
}

// A streaming release also serves ordinary JSON. Exercise both shapes in
// fresh sessions, including the terminal form required by each decoder.
func (s *ExtensionStore) trialPair(ctx context.Context, ad *compiledAdapter, method, text string) ([]byte, map[string]any, error) {
	call := &ExtensionCall{store: s, adapter: ad}
	defer call.Close()
	input := map[string]any{"model": "fixture-model"}
	output := map[string]any{"completion_tokens": 1}
	if method == "decodeTask" {
		input["content"] = []any{map[string]any{"type": "text", "text": text}}
		output["task_id"], output["status"], output["result_ref"] = "synthetic-1", "succeeded", "synthetic-1"
	} else {
		input["messages"] = []any{map[string]any{"role": "user", "content": text}}
		if ad.input.Accepts("stream") {
			input["stream"] = method == "decodeEvent"
		}
		output["text"], output["finish_reason"], output["prompt_tokens"] = text, "stop", 1
	}
	body, err := call.encode(ctx, input)
	if err != nil {
		return nil, nil, err
	}
	decode := func() (map[string]any, error) {
		sample, err := ad.output.Fixture(output)
		if err != nil {
			return nil, err
		}
		if ad.singleChoice && method == "decodeEvent" {
			sample = singleChunkFixture(sample)
		} else if ad.singleChoice {
			sample = singleTextFixture(sample)
		}
		raw, err := json.Marshal(sample)
		if err != nil {
			return nil, err
		}
		return call.decode(ctx, method, raw)
	}
	var delta map[string]any
	if method == "decodeEvent" {
		output["finish_reason"] = ""
		delta, err = decode()
		if err != nil || delta["finish_reason"] != "" {
			return nil, nil, ErrAdapterOutput
		}
		output["finish_reason"], output["text"] = "stop", ""
	}
	canonical, err := decode()
	if err != nil {
		return nil, nil, err
	}
	if method == "decodeTask" {
		if canonical["status"] != "succeeded" || canonical["result_ref"] != "synthetic-1" {
			return nil, nil, ErrAdapterOutput
		}
	} else if canonical["finish_reason"] == "" {
		return nil, nil, ErrAdapterOutput
	}
	if delta != nil {
		return body, map[string]any{"delta": delta, "terminal": canonical}, nil
	}
	return body, canonical, nil
}

func (e *ExtensionCall) closeWorker() {
	if e.worker != nil {
		e.worker.Close()
		e.worker = nil
	}
}

// Media data and signed URLs are never passed to plugins. The host accepts
// only pre-existing asset references on this operation.
func taskContentReferences(raw any) bool {
	items, ok := raw.([]any)
	if !ok || len(items) == 0 {
		return false
	}
	for _, item := range items {
		fields, ok := item.(map[string]any)
		if !ok || len(fields) != 2 {
			return false
		}
		kind, _ := fields["type"].(string)
		switch kind {
		case "text":
			if _, ok := fields["text"].(string); !ok {
				return false
			}
		case "image_url", "audio_url", "video_url":
			media, ok := fields[kind].(map[string]any)
			if !ok || len(media) != 1 {
				return false
			}
			link, _ := media["url"].(string)
			ref, found := strings.CutPrefix(link, "asset://")
			if !found || !forward.ValidAdapterRef(ref) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

type ExtensionTaskResult struct {
	TaskID, Status, ResultRef string
	CompletionTokens          int64
}

func (e *ExtensionCall) DecodeTask(ctx context.Context, raw []byte) (ExtensionTaskResult, error) {
	defer e.closeWorker()
	if e.adapter.manifest.Operation != "video.task" {
		return ExtensionTaskResult{}, ErrAdapterUnavailable
	}
	out, err := e.decode(ctx, "decodeTask", raw)
	if err != nil {
		return ExtensionTaskResult{}, err
	}
	var result ExtensionTaskResult
	result.TaskID, _ = out["task_id"].(string)
	result.Status, _ = out["status"].(string)
	result.ResultRef, _ = out["result_ref"].(string)
	if n, ok := out["completion_tokens"].(json.Number); ok {
		result.CompletionTokens, _ = n.Int64()
	}
	if result.TaskID == "" {
		return ExtensionTaskResult{}, ErrAdapterOutput
	}
	return result, nil
}
