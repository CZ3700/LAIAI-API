package forward

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
)

const (
	AuthBearer      = "bearer"
	AuthToken       = "token"
	AuthXAPIKey     = "x-api-key"
	AuthXGoogAPIKey = "x-goog-api-key"
	AuthQueryKey    = "query_key"
	AuthKey         = "key"
	AuthJimeng      = "jimeng"
	AuthTencentVOD  = "tencent_vod"
	AuthTencentMPS  = "tencent_mps"
	AuthVolcTTS     = "volcengine_tts"
)

// ValidateAuthType 校验转发鉴权方式是否在受支持的白名单内（空串表示使用协议默认鉴权）。
func ValidateAuthType(authType string) error {
	switch strings.ToLower(strings.TrimSpace(authType)) {
	case "", AuthBearer, AuthToken, AuthXAPIKey, AuthXGoogAPIKey, AuthQueryKey, AuthKey,
		AuthJimeng, AuthTencentVOD, AuthTencentMPS, AuthVolcTTS:
		return nil
	default:
		return fmt.Errorf("unsupported auth_type %q", authType)
	}
}

// ValidatePathTemplate 校验规则中的路径模板，阻断绝对 URL、协议相对路径（//evil）与目录穿越（..）。
func ValidatePathTemplate(raw string) error {
	p := strings.TrimSpace(raw)
	if p == "" {
		return nil
	}
	if strings.Contains(p, "://") || strings.HasPrefix(p, "//") || strings.Contains(p, `\`) {
		return fmt.Errorf("path template %q must be a relative HTTP path, not a full URL", raw)
	}
	pathPart, _, _ := strings.Cut(p, "?")
	for seg := range strings.SplitSeq(pathPart, "/") {
		if seg == ".." {
			return fmt.Errorf("path template %q must not contain '..' traversal segments", raw)
		}
	}
	return nil
}

// JoinUpstreamURL 安全拼接渠道 baseURL 与规则相对路径 upstreamPath：
// 1. 拒绝携带 scheme 或 // 的外部主机覆盖（防配置侧 SSRF 逃逸）；
// 2. 自动消除重复版本前缀（如 baseURL 含 /api/v3 且 upstreamPath 也以 /api/v3/ 开头）；
// 3. 保留 upstreamPath 中合法的 query 参数。
func JoinUpstreamURL(baseURL, upstreamPath string) (*url.URL, error) {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		return nil, errors.New("empty channel base_url")
	}
	parsedBase, err := url.Parse(base)
	if err != nil || parsedBase.Scheme == "" || parsedBase.Host == "" {
		return nil, fmt.Errorf("invalid channel base_url %q", baseURL)
	}

	up := strings.TrimSpace(upstreamPath)
	if up == "" {
		return parsedBase, nil
	}
	if err := ValidatePathTemplate(up); err != nil {
		return nil, err
	}
	if !strings.HasPrefix(up, "/") {
		up = "/" + up
	}

	upPath, upQuery, hasQuery := strings.Cut(up, "?")
	cleanUpPath := path.Clean(upPath)
	if !strings.HasPrefix(cleanUpPath, "/") {
		cleanUpPath = "/" + cleanUpPath
	}

	basePath := strings.TrimRight(parsedBase.Path, "/")
	finalPath := cleanUpPath
	if basePath != "" && cleanUpPath != basePath && !strings.HasPrefix(cleanUpPath, basePath+"/") {
		finalPath = basePath + cleanUpPath
	}

	out := *parsedBase
	out.Path = finalPath
	out.RawPath = ""
	if hasQuery {
		if out.RawQuery != "" {
			out.RawQuery = out.RawQuery + "&" + upQuery
		} else {
			out.RawQuery = upQuery
		}
	}
	return &out, nil
}

// ApplyAuth 将解密后的渠道凭证按指定鉴权策略注入上游请求，避免业务包重复硬编码鉴权分支。
// 对于需要请求体参与 HMAC 签名的协议（jimeng / tencent_vod / tencent_mps），若调用方已完成签名则保留原头。
func ApplyAuth(req *http.Request, authType, credential string) {
	if req == nil {
		return
	}
	switch strings.ToLower(strings.TrimSpace(authType)) {
	case AuthToken:
		tok := strings.TrimSpace(credential)
		tok = strings.TrimPrefix(tok, "Token ")
		tok = strings.TrimPrefix(tok, "Bearer ")
		req.Header.Set("Authorization", "Token "+tok)
	case AuthXAPIKey:
		req.Header.Del("Authorization")
		req.Header.Set("x-api-key", credential)
	case AuthVolcTTS:
		req.Header.Del("Authorization")
		req.Header.Set("X-Api-Key", credential)
	case AuthXGoogAPIKey:
		req.Header.Del("Authorization")
		req.Header.Set("x-goog-api-key", credential)
	case AuthQueryKey:
		req.Header.Del("Authorization")
		q := req.URL.Query()
		q.Set("key", credential)
		req.URL.RawQuery = q.Encode()
	case AuthKey:
		tok := strings.TrimPrefix(strings.TrimSpace(credential), "Key ")
		req.Header.Set("Authorization", "Key "+tok)
	case AuthJimeng, AuthTencentVOD, AuthTencentMPS:
		// 签名类鉴权已在适配器构造完整 body 后写入 Authorization/X-Date/X-TC-*，此处绝不覆盖为 Bearer。
		return
	default:
		existing := req.Header.Get("Authorization")
		if strings.HasPrefix(existing, "HMAC-SHA256 ") || strings.HasPrefix(existing, "TC3-HMAC-SHA256 ") {
			return
		}
		if strings.HasPrefix(existing, "Bearer ") && (strings.Contains(credential, ":") || strings.Contains(credential, "|")) {
			return
		}
		tok := strings.TrimPrefix(strings.TrimSpace(credential), "Bearer ")
		req.Header.Set("Authorization", "Bearer "+tok)
	}
}

// AdapterEndpoint describes upstream paths only. Methods, authentication,
// addresses and transport are owned by the gateway, never by plugin output.
type AdapterEndpoint struct {
	Key                          AdapterKey
	Path, PollPath, DownloadPath string
}

type AdapterAction int

const (
	AdapterSubmit AdapterAction = iota
	AdapterPoll
	AdapterDownload
)

var adapterSegment = regexp.MustCompile(`^[a-zA-Z0-9_~-][a-zA-Z0-9_.~-]{0,191}$`)

func ValidAdapterRef(ref string) bool { return adapterSegment.MatchString(ref) }

func validAdapterPath(p string, needsRef bool) bool {
	if !strings.HasPrefix(p, "/") || len(p) > 512 {
		return false
	}
	refs := 0
	for _, part := range strings.Split(p[1:], "/") {
		if part == "{task_id}" {
			refs++
			continue
		}
		if !adapterSegment.MatchString(part) {
			return false
		}
		switch strings.ToLower(part) {
		case "admin", "auth", "login", "oauth", "management", "internal":
			return false
		}
	}
	return needsRef && refs == 1 || !needsRef && refs == 0
}

func (ep AdapterEndpoint) Validate() error {
	if !validAdapterPath(ep.Path, false) {
		return ErrMapping
	}
	switch ep.Key.Operation {
	case "chat.text":
		if ep.PollPath != "" || ep.DownloadPath != "" {
			return ErrMapping
		}
	case "video.task":
		if !validAdapterPath(ep.PollPath, true) || !validAdapterPath(ep.DownloadPath, true) || ep.PollPath == ep.DownloadPath {
			return ErrMapping
		}
	default:
		return ErrMapping
	}
	return nil
}

func (ep AdapterEndpoint) Request(ctx context.Context, base, auth, secret string, action AdapterAction, ref string, body []byte) (*http.Request, error) {
	if ep.Validate() != nil || secret == "" || strings.ContainsAny(secret, "\r\n") {
		return nil, ErrMapping
	}
	switch auth {
	case "", AuthBearer, AuthToken, AuthXAPIKey, AuthXGoogAPIKey, AuthKey:
	default:
		return nil, ErrMapping
	}
	method, relative := http.MethodPost, ep.Path
	switch action {
	case AdapterSubmit:
		if ref != "" || len(body) == 0 || len(body) > MaxAdapterMetadata {
			return nil, ErrMapping
		}
	case AdapterPoll, AdapterDownload:
		if ep.Key.Operation != "video.task" || !ValidAdapterRef(ref) || len(body) != 0 {
			return nil, ErrMapping
		}
		method, relative = http.MethodGet, ep.PollPath
		if action == AdapterDownload {
			relative = ep.DownloadPath
		}
		relative = strings.Replace(relative, "{task_id}", ref, 1)
	default:
		return nil, ErrMapping
	}
	target, err := JoinUpstreamURL(base, relative)
	if err != nil || target.User != nil || target.Hostname() == "" || target.RawQuery != "" || target.ForceQuery || target.Fragment != "" || (target.Scheme != "https" && target.Scheme != "http") {
		return nil, ErrMapping
	}
	req, err := http.NewRequestWithContext(ctx, method, target.String(), bytes.NewReader(body))
	if err != nil {
		return nil, ErrMapping
	}
	if method == http.MethodPost {
		// Never let net/http rewind a potentially accepted submission.
		req.GetBody = nil
		req.Header.Set("Content-Type", "application/json")
	}
	ApplyAuth(req, auth, secret)
	return req, nil
}
