package task

import (
	"context"
	"io"
	"maps"
	"mime"
	"net/http"
	"reflect"
	"time"

	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/relay"
)

func (s *Service) extensionStore() *relay.ExtensionStore {
	if s.Extensions != nil {
		return s.Extensions
	}
	return relay.NewExtensionStore(s.DB)
}

func (s *Service) acceptsNativeTask(ctx context.Context, orgID, keyID uint64, taskID string) bool {
	return s.extensionStore().AcceptsBuiltinTask(ctx, orgID, keyID, taskID)
}

// Filter each hydrated subtarget before ordering or selecting credentials.
// Parent actions use their pinned route. Unscoped, generic creation keeps
// the ordinary picker, including signed extensions.
func (s *Service) nativeTaskFilter(ctx context.Context, p mediaPolicy, in SubmitInput, path string) func(*relay.Channel) error {
	if in.parent != nil || in.PinChannelID != 0 || (relay.VendorFamily(ctx) == "" && in.creativeVersion == "" && !needsVideoCapability(in)) {
		return nil
	}
	return func(ch *relay.Channel) error {
		if ch == nil || !usesNativeTask(ch.Provider, ch.Converter) {
			return relay.ErrNoChannel
		}
		probe := cloneSubmitInput(in)
		_, err := s.configureTaskRoute(ctx, p, &probe, &submitCandidate{channel: ch}, path, "")
		return err
	}
}

func usesNativeTask(provider, converter string) bool {
	_, native := relay.ProfileFor(provider)
	return native || taskAdaptors[provider] != nil || converter != ""
}

// An extension is resolved by the authenticated task identity, never a
// provider name from the request body. Native task adaptors remain first.
func (s *Service) taskAdaptor(ctx context.Context, ch *relay.Channel, fwd *forward.ResolvedForward, orgID, keyID uint64, model, taskID string, original *Task) (Adaptor, error) {
	continuation := original != nil
	if ch == nil || (!continuation && !relay.AllowsVendor(ctx, ch.Provider)) {
		return nil, ErrNoTaskAdaptor
	}
	if usesNativeTask(ch.Provider, ch.Converter) {
		if continuation && !s.acceptsNativeTask(ctx, orgID, keyID, taskID) {
			return nil, relay.ErrAdapterUnavailable
		}
		if native, ok := googleVideoAdapter(ctx, ch, original); ok {
			if fwd != nil {
				return nil, ErrNoTaskAdaptor
			}
			return native, nil
		}
		ad, err := adaptorForTask(ch.Provider, fwd)
		if !continuation && fwd != nil && relay.VendorFamily(ctx) != "" {
			original, e := adaptorFor(ch.Provider)
			if e != nil || reflect.TypeOf(ad) != reflect.TypeOf(original) {
				return nil, ErrNoTaskAdaptor
			}
		}
		return ad, err
	}
	if fwd != nil {
		return nil, ErrNoTaskAdaptor
	}
	call, err := s.extensionStore().Pin(ctx, nil, ch, orgID, keyID, model, "video.task", taskID, false, continuation)
	if err != nil {
		return nil, err
	}
	client := relay.NewGuardedClient(2*time.Minute, ch.OwnerOrgID == 0 && relay.AllowPrivateFromDB(s.DB))
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &extensionTask{service: s, orgID: orgID, keyID: keyID, model: model, taskID: taskID, call: call, client: client, ctx: ctx}, nil
}

func (s *Service) credentialForDispatch(ctx context.Context, ch *relay.Channel, orgID, pinnedCredentialID uint64, model string) (uint64, string, bool) {
	if pinnedCredentialID == 0 && relay.IsVertexOmni(model) && relay.VendorFamily(ctx) == "vertex-ai" {
		if s.Keyring == nil {
			return 0, "", false
		}
		return relay.CredentialForVertexOmni(ctx, s.DB, ch, orgID, model, s.Keyring.Decrypt)
	}
	return relay.CredentialForDispatch(ctx, s.DB, ch, orgID, pinnedCredentialID, model)
}

func (s *Service) credentialForContinuation(ctx context.Context, ch *relay.Channel, orgID, pinnedCredentialID uint64, model string) (uint64, string, bool) {
	return relay.CredentialForContinuation(ctx, s.DB, ch, orgID, pinnedCredentialID, model)
}

func (s *Service) validateDispatchCredential(ctx context.Context, ch *relay.Channel, orgID, credentialID uint64, model, enc string) error {
	return relay.ValidateDispatchCredential(ctx, s.DB, ch, orgID, credentialID, model, enc)
}

func (s *Service) recordCredentialResponse(ctx context.Context, ch *relay.Channel, credentialID uint64, model, enc string, resp *http.Response) bool {
	return relay.RecordCredentialResponse(ctx, s.DB, ch, credentialID, model, enc, resp)
}

type taskThrottle struct{ wait time.Duration }

func (e *taskThrottle) Error() string { return "upstream rate limit exceeded" }
func (e *taskThrottle) seconds() int  { return max(1, int((e.wait+time.Second-1)/time.Second)) }

type extensionTask struct {
	retryAfter    time.Duration
	service       *Service
	orgID, keyID  uint64
	model, taskID string
	call          *relay.ExtensionCall
	ctx           context.Context
	client        *http.Client
	queryID       string
	// Set by the authenticated materialized-artifact path, never by the plugin.
	customerTask *Task
	ordinal      int
}

func (*extensionTask) DisableCreateReplay() bool     { return true }
func (a *extensionTask) AdapterClient() *http.Client { return a.client }

func (*extensionTask) EstimateOutputTokens(model string, content []any, params map[string]any) int64 {
	return (openaiVideoTask{}).EstimateOutputTokens(model, content, params)
}

// The durable task is the authority for the account and the opaque
// upstream identifiers. The adapter never receives a caller-provided URL.
func (a *extensionTask) request(ctx context.Context, ch *relay.Channel, credential string, action forward.AdapterAction, ref string, input map[string]any) (*http.Request, error) {
	query := a.service.DB.WithContext(ctx).Model(&Task{}).Select("credential_id", "upstream_model").
		Where("task_id=? AND org_id=? AND api_key_id=? AND channel_id=? AND channel_config_id=? AND model=? AND provider=?",
			a.taskID, a.orgID, a.keyID, ch.ID, ch.SelectedConfigID, a.model, ch.Provider)
	switch action {
	case forward.AdapterPoll:
		query = query.Where("upstream_task_id=?", ref)
	case forward.AdapterDownload:
		if t := a.customerTask; t != nil {
			if t.TaskID != a.taskID || t.OrgID != a.orgID || t.APIKeyID != a.keyID || t.WorkflowVersion != 2 || t.Status != StatusSucceeded || !taskTargetMatches(t, ch) || ref == "" {
				return nil, relay.ErrAdapterUnavailable
			}
			_, item, err := a.service.loadArtifact(ctx, t, a.ordinal)
			if err != nil || item.Ref != ref || item.URL != "" {
				return nil, relay.ErrAdapterUnavailable
			}
			query = query.Where("status=?", StatusSucceeded)
		} else {
			query = query.Where("result_ref=?", ref)
		}
	}
	var task Task
	if query.Take(&task).Error != nil {
		return nil, relay.ErrAdapterUnavailable
	}
	if action == forward.AdapterSubmit {
		// The host resolved the upstream name when it reserved this attempt.
		// Applying a second alias here could select an unrelated deployment.
		if task.UpstreamModel == "" || input["model"] != a.model && input["model"] != task.UpstreamModel {
			return nil, relay.ErrAdapterUnavailable
		}
		input["model"] = task.UpstreamModel
	}
	req, err := a.call.TaskRequest(ctx, ch, task.CredentialID, credential, action, ref, input)
	if err != nil || action != forward.AdapterSubmit {
		return req, err
	}
	if r, ok := a.service.routeAuthority(); ok {
		if allowed, wait := r.CheckAdapterCooldown(ctx, req, ch, task.CredentialID, task.UpstreamModel); !allowed {
			if req.Body != nil {
				_ = req.Body.Close()
			}
			if wait > 0 {
				return nil, &taskThrottle{wait: wait}
			}
			return nil, errUnavailable
		}
	}
	return req, nil
}

func (a *extensionTask) SubmitRequest(ctx context.Context, ch *relay.Channel, credential string, in SubmitInput) (*http.Request, error) {
	payload := make(map[string]any, len(in.Params)+2)
	maps.Copy(payload, in.Params)
	// Signed video drivers are polled. Customer and platform callbacks
	// belong to the host's encrypted delivery records, never the plugin.
	opts, _ := payload["options"].(map[string]any)
	_, hasNestedCallback := opts["callback_url"]
	RewriteUpstreamCallbackURL(payload, "")
	if hasNestedCallback && len(opts) == 1 {
		delete(payload, "options")
	}
	payload["content"], payload["model"] = in.Content, in.Model
	return a.request(ctx, ch, credential, forward.AdapterSubmit, "", payload)
}

func (a *extensionTask) QueryRequest(ctx context.Context, ch *relay.Channel, credential, id string) (*http.Request, error) {
	a.queryID = id
	return a.request(ctx, ch, credential, forward.AdapterPoll, id, nil)
}

func (a *extensionTask) read(response *http.Response) (relay.ExtensionTaskResult, error) {
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		// A conflict may refer to a creation that is still in progress.
		// Only a signed parameter rejection without contrary acceptance
		// evidence can settle a customer's task synchronously.
		code := response.StatusCode
		category := a.call.ErrorCategory(code)
		if (code == http.StatusBadRequest || code == http.StatusUnprocessableEntity) && category == "invalid_request" &&
			(len(response.Header.Values("X-Task-Accepted")) == 0 || explicitlyDeclined(response)) {
			return relay.ExtensionTaskResult{}, &UpstreamRejectedError{StatusCode: code, Message: category}
		}
		return relay.ExtensionTaskResult{}, relay.ErrAdapterOutput
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, forward.MaxAdapterMetadata+1))
	if err != nil {
		return relay.ExtensionTaskResult{}, relay.ErrAdapterOutput
	}
	return a.call.DecodeTask(a.ctx, raw)
}

func (a *extensionTask) ParseSubmit(resp *http.Response) (string, error) {
	result, err := a.read(resp)
	return result.TaskID, err
}

func (a *extensionTask) ParseQuery(resp *http.Response) (QueryResult, error) {
	result, err := a.read(resp)
	if err != nil || result.Status == "" || result.TaskID != a.queryID {
		return QueryResult{}, relay.ErrAdapterOutput
	}
	return QueryResult{Status: result.Status, ResultRef: result.ResultRef, CompletionTokens: result.CompletionTokens}, nil
}

// The plugin never sees the media bytes. A signed relative path and an
// opaque reference are resolved only against the original guarded origin.
func (a *extensionTask) StreamResult(ctx context.Context, client *http.Client, ch *relay.Channel, credential, ref string) (io.ReadCloser, string, error) {
	req, err := a.request(ctx, ch, credential, forward.AdapterDownload, ref, nil)
	if err != nil {
		return nil, "", err
	}
	if client == nil {
		return nil, "", relay.ErrAdapterUnavailable
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", err
	}
	mediaType, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	switch mediaType {
	case "application/octet-stream":
		mediaType = "video/mp4"
	case "video/mp4", "video/webm", "video/quicktime":
	default:
		err = relay.ErrAdapterOutput
	}
	if err != nil || resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, "", relay.ErrAdapterOutput
	}
	return resp.Body, mediaType, nil
}
