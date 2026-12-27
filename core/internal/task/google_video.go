package task

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/laiai/laiai-next/core/internal/relay"
)

// Only native creates and their pinned continuations use this adapter. Never
// make the Vertex chat adapter a fallback for general-purpose video requests.
type nativeVeoTask struct {
	channel          *relay.Channel
	client           *http.Client
	model, operation string
	target           relay.VeoTarget
	omni             bool
}

func nativeVeoVersion(provider string) string {
	switch provider {
	case "veo":
		return googleVideoVersion
	case "vertex":
		return vertexVideoVersion
	default:
		return ""
	}
}

func (a *nativeVeoTask) plan(in *SubmitInput, model string, policy mediaPolicy) error {
	if relay.IsVertexOmni(model) || relay.IsVertexOmni(in.Model) {
		if in.host == nil || in.host.Vendor != "vertex-ai" || !in.versioned || model != in.Model || !a.channel.AllowsVertexOmni(model) {
			return relay.ErrNoChannel
		}
		if slices.Contains(policy.DisabledAdapters, "vertex/"+omniVideoAction+"/"+omniVideoVersion) {
			return errUnsupportedAction
		}
		a.model, a.omni = model, true
		in.protocol = nativeProtocol{Version: omniVideoVersion, Action: omniVideoAction, Native: true}
		return nil
	}
	if !a.channel.AllowsVeo(model) {
		return relay.ErrNoChannel
	}
	version := nativeVeoVersion(a.channel.Provider)
	if slices.Contains(policy.DisabledAdapters, a.channel.Provider+"/"+predictVideo+"/"+version) {
		return errUnsupportedAction
	}
	a.model = model
	in.protocol = nativeProtocol{Version: version, Action: predictVideo, Native: true}
	return nil
}

// Bind each hop to the actual slot before any credential check. In particular,
// managed Vertex grants must travel into the dispatch lease and transport.
func (s *Service) authorizeVeo(ctx context.Context, ad Adaptor, id uint64, credential string) (context.Context, error) {
	a, ok := ad.(*nativeVeoTask)
	if !ok {
		return ctx, nil
	}
	a.client = s.Client
	var manager *relay.CredentialManager
	if rl, ok := s.routeAuthority(); ok {
		manager = rl.CredentialLeases
	}
	if manager == nil {
		manager = relay.NewCredentialManager(s.DB, s.Keyring)
	}
	var err error
	ctx, a.target, err = manager.AuthorizeVeo(ctx, a.channel, id, credential, a.model)
	return ctx, err
}

// Operation requests must stay on the exact resource even when a proxy
// redirects within one origin. Google file downloads use the media guard.
func pinnedVeoClient(client *http.Client) *http.Client {
	strict := *client
	strict.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &strict
}

func (a *nativeVeoTask) AdapterClient() *http.Client { return pinnedVeoClient(a.client) }

func (*nativeVeoTask) DisableCreateReplay() bool { return true }

func (a *nativeVeoTask) EstimateOutputTokens(_ string, content []any, params map[string]any) int64 {
	return veoTask{}.EstimateOutputTokens(a.model, content, params)
}

func (a *nativeVeoTask) request(ctx context.Context, path string, payload any) (*http.Request, error) {
	method := http.MethodGet
	var body io.Reader
	if payload != nil {
		method = http.MethodPost
		data, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.target.BaseURL+"/"+path, body)
	if err != nil {
		return nil, errUnavailable
	}
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	a.target.Authorize(req)
	return req, nil
}

func (a *nativeVeoTask) SubmitRequest(ctx context.Context, ch *relay.Channel, _ string, in SubmitInput) (*http.Request, error) {
	if a.model != in.wireModel(ch) || a.target.Resource == "" || !in.protocol.Native {
		return nil, errUnavailable
	}
	if a.omni {
		if in.protocol.Version != omniVideoVersion || in.protocol.Action != omniVideoAction || in.RawBody["model"] != a.model {
			return nil, errUnavailable
		}
		return a.request(ctx, a.target.Resource, in.RawBody)
	}
	if in.protocol.Action != predictVideo {
		return nil, errUnavailable
	}
	return a.request(ctx, a.target.Resource+":"+predictVideo, in.RawBody)
}

var veoOperationID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,255}$`)

func (a *nativeVeoTask) accepts(name string) bool {
	prefix := a.target.Resource + "/operations/"
	if a.omni {
		prefix = a.target.Resource + "/"
	}
	id, ok := strings.CutPrefix(name, prefix)
	return a.target.Resource != "" && ok && validRemoteID(name) && veoOperationID.MatchString(id)
}

func (a *nativeVeoTask) ParseSubmit(resp *http.Response) (string, error) {
	if resp.StatusCode == http.StatusBadRequest &&
		(len(resp.Header.Values("X-Task-Accepted")) == 0 || explicitlyDeclined(resp)) {
		// Do not retain the provider error body. It may contain the prompt,
		// account identifier or authentication material.
		return "", &UpstreamRejectedError{400, "invalid video request"}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", errUnavailable
	}
	_, body, err := readTaskReceipt(resp, 1<<20)
	if err != nil {
		return "", ErrMissingUpstreamTaskID
	}
	name, _ := body["name"].(string)
	if a.omni {
		switch body["status"] {
		case "queued", "in_progress", "completed":
		default:
			return "", ErrMissingUpstreamTaskID
		}
		if !cleanOmniResult(body) {
			return "", ErrMissingUpstreamTaskID
		}
		name = a.interactionName(body)
	}
	if !a.accepts(name) || body["error"] != nil {
		return "", ErrMissingUpstreamTaskID
	}
	return name, nil
}

func (a *nativeVeoTask) QueryRequest(ctx context.Context, _ *relay.Channel, _ string, name string) (*http.Request, error) {
	if !a.accepts(name) || name != a.operation {
		return nil, errRemoteConflict
	}
	if a.omni {
		return a.request(ctx, name, nil)
	}
	if a.channel.Provider == "vertex" {
		return a.request(ctx, a.target.Resource+":"+fetchVideo, map[string]string{"operationName": name})
	}
	return a.request(ctx, name, nil)
}

// Vertex inline clips can exceed the normal one-MiB receipt size. Enforce the
// same absolute JSON ceiling as the relay even with no Content-Length. Decode
// once and reject duplicate fields or a second JSON value before settlement.
const maxVertexOperationBytes int64 = 64 << 20

func readVideoOperation(resp *http.Response, vertex bool) (map[string]any, error) {
	if resp.StatusCode != http.StatusOK {
		return nil, errUnavailable
	}
	if !vertex {
		_, body, err := readTaskReceipt(resp, 1<<20)
		return body, err
	}
	if resp.ContentLength > maxVertexOperationBytes {
		return nil, errUnavailable
	}
	reader := &io.LimitedReader{R: resp.Body, N: maxVertexOperationBytes + 1}
	decoder := json.NewDecoder(reader)
	// The byte allowance is for one large value (the clip). Bound the
	// decoded tree separately so unrelated arrays cannot exhaust memory.
	remaining := 4096
	value, ok := decodeTaskValue(decoder, 0, &remaining)
	body, object := value.(map[string]any)
	if !ok || !object {
		return nil, errRemoteConflict
	}
	if _, err := decoder.Token(); err != io.EOF || reader.N <= 0 {
		return nil, errRemoteConflict
	}
	return body, nil
}

func (a *nativeVeoTask) ParseQuery(resp *http.Response) (QueryResult, error) {
	return a.ParseQueryFor(resp, a.operation)
}

func (a *nativeVeoTask) ParseQueryFor(resp *http.Response, remote string) (QueryResult, error) {
	if remote == "" || remote != a.operation {
		return QueryResult{}, errRemoteConflict
	}
	result, _, err := a.operationResult(resp)
	return result, err
}

func (a *nativeVeoTask) operationResult(resp *http.Response) (QueryResult, string, error) {
	vertex := a.channel.Provider == "vertex"
	body, err := readVideoOperation(resp, vertex)
	if err != nil {
		return QueryResult{}, "", err
	}
	if a.omni {
		return a.interactionResult(body)
	}
	name, _ := body["name"].(string)
	if name != a.operation || !a.accepts(name) {
		return QueryResult{}, "", errRemoteConflict
	}
	// A result or error is authoritative only on a completed operation.
	// Contradictory receipts leave the hold untouched until reconciliation.
	done, present := body["done"]
	if !present || done == false {
		if body["error"] != nil || body["response"] != nil {
			return QueryResult{}, "", errRemoteConflict
		}
		return QueryResult{Status: StatusRunning}, "", nil
	}
	if done != true {
		return QueryResult{}, "", errRemoteConflict
	}
	if raw, present := body["error"]; present {
		failure, ok := raw.(map[string]any)
		message, _ := failure["message"].(string)
		code, _ := failure["code"].(float64)
		if !ok || (message == "" && code == 0) || body["response"] != nil {
			return QueryResult{}, "", errRemoteConflict
		}
		return QueryResult{Status: StatusFailed, FailReason: "upstream video generation failed"}, "", nil
	}
	result, _ := body["response"].(map[string]any)
	if !vertex {
		result, _ = result["generateVideoResponse"].(map[string]any)
	}
	if filtered, _ := result["raiMediaFilteredCount"].(float64); filtered > 0 {
		return QueryResult{Status: StatusFailed, FailReason: "video filtered"}, "", nil
	}
	if vertex {
		videos, _ := result["videos"].([]any)
		if len(videos) != 1 {
			return QueryResult{}, "", errRemoteConflict
		}
		video, _ := videos[0].(map[string]any)
		data, _ := video["bytesBase64Encoded"].(string)
		media, _ := video["mimeType"].(string)
		if video["gcsUri"] != nil {
			return QueryResult{}, "", errRemoteConflict
		}
		return inlineVertexVideo(name, media, data, decodeGoogleMedia)
	}
	samples, _ := result["generatedSamples"].([]any)
	if len(samples) != 1 {
		return QueryResult{}, "", errRemoteConflict
	}
	sample, _ := samples[0].(map[string]any)
	video, _ := sample["video"].(map[string]any)
	uri, _ := video["uri"].(string)
	ref, ok := a.fileRef(uri)
	if !ok {
		return QueryResult{}, "", errRemoteConflict
	}
	return QueryResult{Status: StatusSucceeded, ResultRef: ref}, "", nil
}

// Only the operation, type and digest survive settlement. A later fetch
// must deliver the same bytes even if the resource name is unchanged.
func inlineVertexVideo(name, media, data string, decode func(io.Writer, string) bool) (QueryResult, string, error) {
	sum := sha256.New()
	if !videoMediaType(media) || !decode(sum, data) {
		return QueryResult{}, "", errRemoteConflict
	}
	ref := name + "#" + media + "#" + hex.EncodeToString(sum.Sum(nil))
	clip := Artifact{Kind: "video", Ref: ref, MediaType: media}
	return QueryResult{Status: StatusSucceeded, ResultRef: ref, Artifacts: []Artifact{clip}}, data, nil
}

// Files must belong to the selected channel. Normalize the public API file
// path and discard all provider query credentials before persistence.
func (a *nativeVeoTask) fileRef(uri string) (string, bool) {
	u, err := url.Parse(uri)
	if err != nil || u.User != nil || u.Fragment != "" || u.RawPath != "" {
		return "", false
	}
	root, err := url.Parse(a.target.BaseURL)
	if err != nil || !strings.EqualFold(u.Scheme, root.Scheme) || !strings.EqualFold(u.Host, root.Host) {
		return "", false
	}
	file, ok := strings.CutPrefix(u.Path, root.Path+"/files/")
	id, download := strings.CutSuffix(file, ":download")
	if !ok || !download || !veoOperationID.MatchString(id) {
		return "", false
	}
	u.RawQuery = "alt=media"
	return u.String(), true
}

func videoMediaType(media string) bool {
	return media == "video/mp4" || media == "video/webm"
}

func vertexVideoMediaType(name, ref string) string {
	suffix, ok := strings.CutPrefix(ref, name+"#")
	media, sum, found := strings.Cut(suffix, "#")
	if !ok || name == "" || !found || !videoMediaType(media) || len(sum) != 2*sha256.Size {
		return ""
	}
	return media
}

func (a *nativeVeoTask) StreamResult(ctx context.Context, client *http.Client, ch *relay.Channel, key, ref string) (io.ReadCloser, string, error) {
	if ch.Provider == "veo" {
		file, ok := a.fileRef(ref)
		if !ok {
			return nil, "", errRemoteConflict
		}
		stream, rawType, err := (veoTask{}).StreamResult(ctx, client, ch, key, file)
		if err != nil {
			return nil, "", err
		}
		media, _, err := mime.ParseMediaType(rawType)
		if err != nil || !videoMediaType(media) {
			stream.Close()
			return nil, "", errRemoteConflict
		}
		return stream, media, nil
	}
	media := vertexVideoMediaType(a.operation, ref)
	if media == "" {
		return nil, "", errRemoteConflict
	}
	req, err := a.QueryRequest(ctx, ch, key, a.operation)
	if err != nil {
		return nil, "", err
	}
	resp, err := pinnedVeoClient(client).Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	result, encoded, err := a.operationResult(resp)
	if err != nil || result.Status != StatusSucceeded || result.ResultRef != ref || encoded == "" {
		return nil, "", errRemoteConflict
	}
	return io.NopCloser(base64.NewDecoder(base64.StdEncoding.Strict(), strings.NewReader(encoded))), media, nil
}

// Continuations derive the wire protocol from the original persisted task,
// independent of whether its public ingress has since been turned off.
func googleVideoAdapter(ctx context.Context, ch *relay.Channel, original *Task) (*nativeVeoTask, bool) {
	version := nativeVeoVersion(ch.Provider)
	if version == "" {
		return nil, false
	}
	if original != nil {
		meta := parseTaskRequestMeta(original.RequestMetaJSON)
		if meta.AdapterVersion == omniVideoVersion {
			if ch.Provider != "vertex" || original.WorkflowVersion != 2 || !relay.IsVertexOmni(original.UpstreamModel) ||
				meta.ProtocolAction != omniVideoAction || meta.Host == nil || meta.Host.Vendor != "vertex-ai" {
				return nil, false
			}
			return &nativeVeoTask{channel: ch, model: original.UpstreamModel, operation: original.UpstreamTaskID, omni: true}, true
		}
		if meta.AdapterVersion != version || relay.IsVertexOmni(original.UpstreamModel) {
			return nil, false
		}
		return &nativeVeoTask{channel: ch, model: original.UpstreamModel, operation: original.UpstreamTaskID}, true
	}
	family := relay.VendorFamily(ctx)
	if family == "google" && ch.Provider == "veo" || family == "vertex-ai" && ch.Provider == "vertex" {
		return &nativeVeoTask{channel: ch}, true
	}
	return nil, false
}
