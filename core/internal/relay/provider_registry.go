package relay

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/forward"
)

const AdapterHostVersion = 1

var (
	ErrAdapterUnavailable = errors.New("adapter: unapproved or unavailable")
	ErrAdapterConflict    = errors.New("adapter: version conflict")
	ErrAdapterOutput      = errors.New("adapter: invalid response")
	providerName          = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,47}$`)
	releaseName           = regexp.MustCompile(`^(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5})$`)
	signingKeyName        = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
)

// SignedAdapter is an upload envelope, not a runtime descriptor. The signing
// key is installed by the operator outside the database and the admin API.
type SignedAdapter struct {
	KeyID     string          `json:"key_id"`
	ExpiresAt int64           `json:"expires_at"`
	Manifest  json.RawMessage `json:"manifest"`
	Script    string          `json:"script,omitempty"`
	Signature []byte          `json:"signature"`
}

// SigningBytes binds the compact manifest, script, key name and expiry.
// Script bytes and JSON are separately hashed so concatenations are unambiguous.
// Compact through encoding/json so JSON transport escaping is stable.
func (p SignedAdapter) SigningBytes() ([]byte, error) {
	if !signingKeyName.MatchString(p.KeyID) || len(p.Script) > 256<<10 || len(p.Manifest) > 256<<10 || p.ExpiresAt <= 0 {
		return nil, ErrAdapterUnavailable
	}
	raw, err := json.Marshal(p.Manifest)
	if err != nil {
		return nil, ErrAdapterUnavailable
	}
	return fmt.Appendf(nil, "laiai-adapter/v1\n%s\n%d\n%x\n%x", p.KeyID, p.ExpiresAt, sha256.Sum256(raw), sha256.Sum256([]byte(p.Script))), nil
}

func (p SignedAdapter) digest() string {
	msg, err := p.SigningBytes()
	if err != nil {
		return ""
	}
	digest := sha256.Sum256(msg)
	return hex.EncodeToString(digest[:])
}

type adapterManifest struct {
	Schema int `json:"schema"`
	forward.AdapterKey
	Protocol     string          `json:"protocol"`
	Transport    string          `json:"transport"`
	Driver       string          `json:"driver"`
	Path         string          `json:"path"`
	PollPath     string          `json:"pollPath,omitempty"`
	DownloadPath string          `json:"downloadPath,omitempty"`
	Input        json.RawMessage `json:"input"`
	Output       json.RawMessage `json:"output"`
	Features     struct {
		Stream bool `json:"stream"`
		Tools  bool `json:"tools"`
	} `json:"features"`
	Errors   map[string]string `json:"errors,omitempty"`
	Fixtures []string          `json:"fixtures"`
	HostMin  int               `json:"hostMin,omitempty"`
	HostMax  int               `json:"hostMax,omitempty"`
}

type compiledAdapter struct {
	singleChoice   bool
	manifest       adapterManifest
	endpoint       forward.AdapterEndpoint
	input, output  *forward.Mapping
	script, digest string
	expiresAt      int64
}

// ProviderRegistry is an immutable host-owned table. Compilation of a whole
// input set either succeeds or produces no table. The builtin catalog does
// not depend on a database, signature service or a running JS worker.
type ProviderRegistry struct {
	adapters map[forward.AdapterKey]*compiledAdapter
}

func NewProviderRegistry(keys map[string]ed25519.PublicKey, packages []SignedAdapter, now time.Time) (*ProviderRegistry, error) {
	r := &ProviderRegistry{adapters: make(map[forward.AdapterKey]*compiledAdapter, len(packages))}
	type route struct{ provider, version, path string }
	routes := map[route]bool{}
	for _, pkg := range packages {
		compiled, err := compileAdapter(keys, pkg, now)
		if err != nil {
			return nil, err
		}
		key := compiled.manifest.AdapterKey
		for _, path := range []string{compiled.endpoint.Path, compiled.endpoint.PollPath, compiled.endpoint.DownloadPath} {
			if path == "" {
				continue
			}
			id := route{key.Provider, key.Version, path}
			if routes[id] || r.adapters[key] != nil {
				return nil, ErrAdapterConflict
			}
			routes[id] = true
		}
		r.adapters[key] = compiled
	}
	return r, nil
}

func (r *ProviderRegistry) Lookup(key forward.AdapterKey, stream, tools bool, now time.Time) (*compiledAdapter, error) {
	if r == nil {
		return nil, ErrAdapterUnavailable
	}
	ad := r.adapters[key]
	if ad == nil || ad.expiresAt <= now.Unix() || stream && !ad.manifest.Features.Stream || tools && !ad.manifest.Features.Tools {
		return nil, ErrAdapterUnavailable
	}
	return ad, nil
}

func (pkg SignedAdapter) signedBy(keys map[string]ed25519.PublicKey) bool {
	msg, err := pkg.SigningBytes()
	key := keys[pkg.KeyID]
	return err == nil && len(key) == ed25519.PublicKeySize && ed25519.Verify(key, msg, pkg.Signature)
}

// Two legacy video aliases are resolved by task drivers without a chat
// profile. Neither can be taken over by a released extension.
func nativeProvider(provider string) bool {
	_, known := ProfileFor(provider)
	return known || provider == "ali" || provider == "atp_video"
}

func compileAdapter(keys map[string]ed25519.PublicKey, pkg SignedAdapter, now time.Time) (*compiledAdapter, error) {
	if pkg.ExpiresAt <= now.Unix() || !pkg.signedBy(keys) {
		return nil, ErrAdapterUnavailable
	}
	var m adapterManifest
	if forward.DecodeAdapterJSON(pkg.Manifest, &m) != nil || m.Schema != 1 || !providerName.MatchString(m.Provider) || !releaseName.MatchString(m.Version) {
		return nil, ErrAdapterUnavailable
	}
	if nativeProvider(m.Provider) {
		return nil, ErrAdapterConflict
	}
	if m.HostMin == 0 && m.HostMax == 0 {
		m.HostMin, m.HostMax = 1, 1
	}
	if m.HostMin < 1 || m.HostMin > AdapterHostVersion || m.HostMax < AdapterHostVersion {
		return nil, ErrAdapterUnavailable
	}
	if (m.Driver != "mapping" && m.Driver != "js") || (m.Driver == "js") != (pkg.Script != "") || m.Features.Tools ||
		(m.Transport != "json" && m.Transport != "sse") || (m.Transport == "sse") != m.Features.Stream {
		return nil, ErrAdapterUnavailable
	}
	if len(m.Fixtures) != 3 || !slices.Contains(m.Fixtures, "basic") || !slices.Contains(m.Fixtures, "empty") || !slices.Contains(m.Fixtures, "rejected") {
		return nil, ErrAdapterUnavailable
	}
	for status, category := range m.Errors {
		n, e := strconv.Atoi(status)
		if e != nil || len(status) != 3 || n < 400 || n > 599 {
			return nil, ErrAdapterUnavailable
		}
		switch category {
		case "invalid_request", "invalid_auth", "rate_limit", "upstream_error", "content_filter":
		default:
			return nil, ErrAdapterUnavailable
		}
	}
	ep := forward.AdapterEndpoint{Key: m.AdapterKey, Path: m.Path, PollPath: m.PollPath, DownloadPath: m.DownloadPath}
	if ep.Validate() != nil {
		return nil, ErrAdapterUnavailable
	}
	input, err := forward.CompileMapping(m.Input, false)
	if err != nil || !input.RequiredDirect("model") {
		return nil, ErrAdapterUnavailable
	}
	output, singleChoice, err := compileAdapterOutput(m)
	if err != nil {
		return nil, ErrAdapterUnavailable
	}
	var inputs, outputs map[string]string
	switch m.Operation {
	case "chat.text":
		if m.Protocol != "openai.chat" || !input.RequiredDirect("messages") || !output.RequiredDirect("text") || !output.Required("finish_reason") || m.Features.Stream && !input.RequiredDirect("stream") {
			return nil, ErrAdapterUnavailable
		}
		inputs = map[string]string{"model": "string", "messages": "array", "max_tokens": "integer", "max_completion_tokens": "integer",
			"temperature": "number", "top_p": "number", "seed": "integer", "stop": "stop", "frequency_penalty": "number", "presence_penalty": "number"}
		if m.Features.Stream {
			inputs["stream"] = "bool"
		}
		outputs = map[string]string{"text": "string", "finish_reason": "string", "prompt_tokens": "integer", "completion_tokens": "integer"}
	case "video.task":
		if m.Protocol != "openai.video" || m.Features.Stream || !input.RequiredDirect("content") || !output.RequiredDirect("task_id") || !output.Accepts("status") || !output.Accepts("result_ref") {
			return nil, ErrAdapterUnavailable
		}
		inputs = map[string]string{"model": "string", "content": "array", "duration": "integer", "seconds": "integer", "resolution": "string",
			"size": "string", "ratio": "string", "frames": "integer", "fps": "integer", "seed": "integer", "watermark": "bool", "generate_audio": "bool"}
		outputs = map[string]string{"task_id": "string", "status": "string", "result_ref": "string", "completion_tokens": "integer"}
	default:
		return nil, ErrAdapterUnavailable
	}
	input, err = input.WithSchema(inputs)
	if err != nil {
		return nil, ErrAdapterUnavailable
	}
	output, err = output.WithSchema(outputs)
	if err != nil {
		return nil, ErrAdapterUnavailable
	}
	// Avoid retaining any caller-owned slices in the read-only registry.
	m.Input = bytes.Clone(m.Input)
	m.Output = bytes.Clone(m.Output)
	return &compiledAdapter{manifest: m, endpoint: ep, input: input, output: output, singleChoice: singleChoice,
		script: pkg.Script, digest: pkg.digest(), expiresAt: pkg.ExpiresAt}, nil
}

// unavailableAdapter is deliberately non-nil: all callers receive a normal
// build failure, including probes and native compatibility entry points.
type unavailableAdapter struct{}

func (unavailableAdapter) buildRequest(context.Context, *Channel, string, map[string]any, bool) (*http.Request, error) {
	return nil, ErrAdapterUnavailable
}
func (unavailableAdapter) pipeJSON(*gin.Context, io.Reader) (usage, int, error) {
	return usage{}, 0, ErrAdapterUnavailable
}
func (unavailableAdapter) pipeSSE(*gin.Context, io.Reader) (usage, int, error) {
	return usage{}, 0, ErrAdapterUnavailable
}
