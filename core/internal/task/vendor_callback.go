package task

import (
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/relay"
	"gorm.io/gorm"
)

const (
	vendorCallbackSigHexLen   = 32
	maxVendorCallbackBodySize = 1 << 20 // 1 MiB
	clientCallbackTimeout     = 15 * time.Second
)

// ValidateSafetyIdentifier checks Ark's safety_identifier constraints:
// 1..64 printable ASCII characters with no whitespace.
func ValidateSafetyIdentifier(s string) bool {
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	for i := range len(s) {
		b := s[i]
		if b < 0x21 || b > 0x7E {
			return false
		}
	}
	return true
}

// DeriveSafetyIdentifier produces a stable, anonymized identifier scoped to org+user
// (or API key when userID is absent). When taskID is non-empty, appends ":<taskID>"
// ("u_<hex12>:<taskID>", 44 bytes) so callbacks can uniquely bind a single task.
func DeriveSafetyIdentifier(secret []byte, orgID uint64, userID *uint64, apiKeyID uint64, taskID string) string {
	if len(secret) == 0 {
		return ""
	}
	subj := fmt.Sprintf("k%d", apiKeyID)
	if userID != nil && *userID > 0 {
		subj = fmt.Sprintf("u%d", *userID)
	}
	mac := hmac.New(sha256.New, secret)
	_, _ = fmt.Fprintf(mac, "ark_safety:%d:%s", orgID, subj)
	sumHex := hex.EncodeToString(mac.Sum(nil))
	if tid := strings.TrimSpace(taskID); tid != "" {
		return "u_" + sumHex[:12] + ":" + tid
	}
	return "u_" + sumHex[:24]
}

// ParseTaskIDFromSafetyIdentifier extracts the embedded platform task_id from "u_<hex12>:<taskID>".
func ParseTaskIDFromSafetyIdentifier(sid string) string {
	trimmed := strings.TrimSpace(sid)
	if !strings.HasPrefix(trimmed, "u_") {
		return ""
	}
	_, tid, ok := strings.Cut(trimmed, ":")
	if !ok {
		return ""
	}
	tid = strings.TrimSpace(tid)
	if (!strings.HasPrefix(tid, "tsk_") && !strings.HasPrefix(tid, "task_")) || !ValidateSafetyIdentifier(tid) {
		return ""
	}
	return tid
}

func isPublicCallbackBaseURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	return !isInternalProxyHost(trimmed)
}

func failedBeforeConnect(err error) bool {
	var dnsErr *net.DNSError
	var op *net.OpError
	return errors.As(err, &dnsErr) || errors.As(err, &op) && op.Op == "dial" || errors.Is(err, syscall.ECONNREFUSED)
}

func isAmbiguousNetworkErr(err error) (bool, string) {
	if err == nil || failedBeforeConnect(err) {
		return false, ""
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true, "submit_timeout"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true, "submit_timeout"
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true, "submit_eof"
	}
	if errors.Is(err, syscall.ECONNRESET) {
		return true, "submit_conn_reset"
	}
	return false, ""
}

func isAmbiguousArkSubmitErr(transportErr, parseErr error) (bool, string) {
	if parseErr != nil {
		if errors.Is(parseErr, ErrMissingUpstreamTaskID) {
			return true, "missing_task_id"
		}
		var stErr *UpstreamStatusError
		if errors.As(parseErr, &stErr) && stErr.StatusCode == http.StatusGatewayTimeout {
			return true, "upstream_504"
		}
		if ok, reason := isAmbiguousNetworkErr(parseErr); ok {
			return true, reason
		}
		return false, ""
	}
	return isAmbiguousNetworkErr(transportErr)
}

var (
	browserOriginMu   sync.RWMutex
	lastBrowserOrigin string
)

func resetBrowserOriginForTest() {
	browserOriginMu.Lock()
	lastBrowserOrigin = ""
	browserOriginMu.Unlock()
}

// NoteBrowserOrigin caches a browser Origin/Referer carrying an explicit non-standard port
// so reverse-proxied API requests with stripped ports can reconstruct the public callback base URL.
func NoteBrowserOrigin(req *http.Request) {
	if req == nil {
		return
	}
	origin := extractHeaderOrigin(req.Header)
	if origin == "" {
		return
	}
	_, originHP, ok := strings.Cut(origin, "://")
	if !ok || !strings.Contains(originHP, ":") {
		return
	}
	if strings.EqualFold(strings.TrimSpace(req.Header.Get("X-Forwarded-Proto")), "https") && strings.HasPrefix(origin, "http://") {
		return
	}
	if fp := strings.TrimSpace(req.Header.Get("X-Forwarded-Port")); fp == "80" || fp == "443" {
		return
	}
	if rawHost := selectRawHost(req); rawHost != "" {
		if !strings.EqualFold(hostOf(rawHost), hostOf(origin)) {
			return
		}
		if strings.Contains(rawHost, ":") && !strings.EqualFold(rawHost, originHP) {
			return
		}
	}
	browserOriginMu.RLock()
	same := lastBrowserOrigin == origin
	browserOriginMu.RUnlock()
	if same {
		return
	}
	browserOriginMu.Lock()
	lastBrowserOrigin = origin
	browserOriginMu.Unlock()
}

// ExtractClientCallbackURL extracts the client callback URL from callback_url,
// options.callback_url, notifyHook (Midjourney), or callBackUrl (Suno).
func ExtractClientCallbackURL(body map[string]any) string {
	if len(body) == 0 {
		return ""
	}
	if s := extractJSONString(body, "callback_url"); s != "" {
		return s
	}
	if opts, ok := body["options"].(map[string]any); ok {
		if s := extractJSONString(opts, "callback_url"); s != "" {
			return s
		}
	}
	if s := extractJSONString(body, "notifyHook"); s != "" {
		return s
	}
	if s := extractJSONString(body, "callBackUrl"); s != "" {
		return s
	}
	return ""
}

// RewriteUpstreamCallbackURL rewrites callback_url, options.callback_url, notifyHook (MJ),
// and callBackUrl (Suno) to systemURL, or deletes them when systemURL is empty.
func RewriteUpstreamCallbackURL(body map[string]any, systemURL string) {
	if len(body) == 0 {
		return
	}
	target := strings.TrimSpace(systemURL)
	if target == "" {
		delete(body, "callback_url")
		delete(body, "notifyHook")
		delete(body, "callBackUrl")
		if opts, ok := body["options"].(map[string]any); ok && opts != nil {
			cp := make(map[string]any, len(opts))
			for k, v := range opts {
				if k != "callback_url" {
					cp[k] = v
				}
			}
			body["options"] = cp
		}
		return
	}
	for _, k := range []string{"callback_url", "notifyHook", "callBackUrl"} {
		if s := extractJSONString(body, k); s != "" {
			body[k] = target
		}
	}
	if opts, ok := body["options"].(map[string]any); ok && opts != nil {
		if s := extractJSONString(opts, "callback_url"); s != "" {
			cp := make(map[string]any, len(opts))
			for k, v := range opts {
				cp[k] = v
			}
			cp["callback_url"] = target
			body["options"] = cp
		}
	}
}

// SignVendorCallback computes a 128-bit (32 hex chars) HMAC-SHA256 signature binding
// both the platform task_id and safety_identifier.
func SignVendorCallback(taskID, safetyIdentifier string, secret []byte) string {
	if len(secret) == 0 || taskID == "" {
		return ""
	}
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte("vendor_cb:" + taskID + ":" + safetyIdentifier))
	return hex.EncodeToString(mac.Sum(nil))[:vendorCallbackSigHexLen]
}

// VerifyVendorCallbackSig verifies the vendor callback HMAC signature in constant time.
func VerifyVendorCallbackSig(taskID, safetyIdentifier string, secret []byte, provided string) bool {
	if len(secret) == 0 || taskID == "" || len(provided) != vendorCallbackSigHexLen {
		return false
	}
	expected := SignVendorCallback(taskID, safetyIdentifier, secret)
	return hmac.Equal([]byte(expected), []byte(provided))
}

// BuildSystemCallbackURL constructs the gateway's signed inbound vendor callback URL.
func BuildSystemCallbackURL(baseURL, taskID, safetyIdentifier string, secret []byte) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" || taskID == "" || len(secret) == 0 {
		return ""
	}
	sig := SignVendorCallback(taskID, safetyIdentifier, secret)
	return base + "/api/v1/relay/vendor-callback/" + url.PathEscape(taskID) + "?sig=" + sig
}

// InferPublicBaseURL determines the externally reachable base URL for callback rewriting.
// Priority: PUBLIC_API_URL env -> ext_settings(public_api_url/site_url) -> spoof-resistant request headers.
func InferPublicBaseURL(req *http.Request, db *gorm.DB) string {
	if env := strings.TrimRight(strings.TrimSpace(os.Getenv("PUBLIC_API_URL")), "/"); env != "" {
		return env
	}
	if db != nil {
		for _, name := range []string{"public_api_url", "site_url"} {
			var row struct{ Value string }
			if err := db.Table("ext_settings").Select("value").Where("name = ?", name).Take(&row).Error; err == nil {
				if val := strings.TrimRight(strings.TrimSpace(row.Value), "/"); val != "" {
					if u, perr := url.Parse(val); perr == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
						return val
					}
				}
			}
		}
	}
	if req == nil {
		return ""
	}
	return inferBaseURLFromRequest(req)
}

func inferBaseURLFromRequest(req *http.Request) string {
	hdr := func(k string) string {
		return strings.TrimSpace(req.Header.Get(k))
	}
	rawHost := selectRawHost(req)
	if rawHost != "" {
		if origin := extractHeaderOrigin(req.Header); origin != "" {
			originOK := strings.EqualFold(hostOf(rawHost), hostOf(origin))
			if originOK && strings.Contains(rawHost, ":") {
				_, originHP, _ := strings.Cut(origin, "://")
				if !strings.EqualFold(rawHost, originHP) {
					originOK = false
				}
			}
			if originOK && strings.EqualFold(hdr("x-forwarded-proto"), "https") && strings.HasPrefix(origin, "http://") {
				originOK = false
			}
			if originOK {
				if fp := hdr("x-forwarded-port"); fp == "80" || fp == "443" {
					if _, originHP, ok := strings.Cut(origin, "://"); ok && strings.Contains(originHP, ":") {
						originOK = false
					}
				}
			}
			if originOK {
				return strings.TrimRight(origin, "/")
			}
		}
		host := rawHost
		if !strings.Contains(rawHost, ":") {
			if fp := hdr("x-forwarded-port"); fp != "" && fp != "80" && fp != "443" {
				host = rawHost + ":" + fp
			} else {
				browserOriginMu.RLock()
				saved := lastBrowserOrigin
				browserOriginMu.RUnlock()
				if saved != "" {
					if _, savedHP, ok := strings.Cut(saved, "://"); ok && strings.HasPrefix(strings.ToLower(savedHP), strings.ToLower(rawHost)+":") {
						if hdr("x-forwarded-proto") == "" {
							return strings.TrimRight(saved, "/")
						}
						host = savedHP
					}
				}
			}
		}
		isIPOrLocal := strings.Contains(strings.ToLower(host), "localhost") || net.ParseIP(hostOf(host)) != nil
		scheme := hdr("x-forwarded-proto")
		if scheme == "" {
			if req.TLS != nil {
				scheme = "https"
			} else if isIPOrLocal && !strings.HasSuffix(host, ":443") {
				scheme = "http"
			} else {
				scheme = "https"
			}
		}
		if scheme != "http" && scheme != "https" {
			scheme = "https"
		}
		return strings.TrimRight(scheme+"://"+host, "/")
	}
	return ""
}

func hostOf(raw string) string {
	s := strings.TrimSpace(raw)
	if _, rest, ok := strings.Cut(s, "://"); ok {
		s = rest
	}
	if pathIdx := strings.IndexByte(s, '/'); pathIdx >= 0 {
		s = s[:pathIdx]
	}
	if host, _, err := net.SplitHostPort(s); err == nil {
		return strings.TrimSpace(host)
	}
	return strings.Trim(strings.TrimSpace(s), "[]")
}

func extractHeaderOrigin(h http.Header) string {
	raw := strings.TrimSpace(h.Get("Origin"))
	if raw == "" || raw == "null" {
		raw = strings.TrimSpace(h.Get("Referer"))
	}
	if raw == "" || raw == "null" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	// Guard against userinfo tricks like https://oursite.com:9001@evil.com.
	return u.Scheme + "://" + u.Host
}

func isInternalProxyHost(raw string) bool {
	h := strings.ToLower(hostOf(raw))
	if h == "" || h == "localhost" || h == "backend" || h == "tb_backend" || strings.HasSuffix(h, ".internal") {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		if v4 := ip.To4(); v4 != nil {
			return v4.IsLoopback() || v4.IsPrivate() || v4.IsLinkLocalUnicast()
		}
		return ip.IsLoopback() || (ip[0]&0xfe) == 0xfc
	}
	return false
}

func selectRawHost(req *http.Request) string {
	xfh := strings.TrimSpace(req.Header.Get("X-Forwarded-Host"))
	host := strings.TrimSpace(req.Host)
	switch {
	case xfh != "" && host != "" && !strings.Contains(xfh, ":") && strings.Contains(host, ":"):
		return host
	case xfh != "" && host != "" && !isInternalProxyHost(host) && !strings.EqualFold(hostOf(xfh), hostOf(host)):
		return host
	case xfh != "":
		return xfh
	default:
		return host
	}
}

func extractJSONString(m map[string]any, key string) string {
	if s, ok := m[key].(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

func extractCallbackUpstreamID(body map[string]any) string {
	id, _ := receiptTaskID(body, "")
	return id
}

// Validate every alias consumed by the adapters before reserving an upstream
// identity, deduplicating an event or acting on a DELETE acknowledgement.
// Product IDs in creations, outputs and media clips are not task identities.
func receiptTaskID(body map[string]any, provider string) (string, bool) {
	return checkReceiptID(body, provider, false)
}

func checkReceiptID(body map[string]any, provider string, allowEmpty bool) (string, bool) {
	for key := range body {
		switch strings.ToLower(key) {
		case "task", "data", "output":
			if key != strings.ToLower(key) {
				return "", false
			}
		}
	}
	var id string
	add := func(obj map[string]any, output bool) bool {
		for key, value := range obj {
			field := strings.ToLower(key)
			if field != "task_id" && (field != "id" || output) {
				continue
			}
			alias, ok := value.(string)
			if allowEmpty && ok && key == field && alias == "" {
				continue
			}
			if !ok || key != field || !validRemoteID(alias) || strings.TrimSpace(alias) != alias || id != "" && alias != id {
				return false
			}
			id = alias
		}
		return true
	}
	taskObj, _ := body["task"].(map[string]any)
	output, _ := body["output"].(map[string]any)
	if !add(body, false) || !add(taskObj, false) || !add(output, true) {
		return "", false
	}
	switch data := body["data"].(type) {
	case map[string]any:
		if !add(data, false) {
			return "", false
		}
	case []any:
		// A flat Suno event wraps media clips in data. For a task batch we
		// only accept a single item without an explicit envelope identity.
		if provider == "suno" && extractJSONString(body, "status") != "" {
			break
		}
		if id == "" && len(data) > 1 {
			return "", false
		}
		if len(data) == 1 {
			row, _ := data[0].(map[string]any)
			if !add(row, false) {
				return "", false
			}
		}
	}
	return id, true
}

func parseCallbackResult(ad Adaptor, raw []byte, remote string) (QueryResult, error) {
	return parseTaskQuery(ad, &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(bytes.NewReader(raw)),
	}, remote)
}

func upstreamTaskIDMatches(stored, reported string) bool {
	if stored == "" || reported == "" {
		return false
	}
	if stored == reported {
		return true
	}
	if strings.HasPrefix(stored, klingActionImage2Video+":") || strings.HasPrefix(stored, klingActionText2Video+":") {
		_, bare := klingDecodeTaskID(stored)
		return bare != "" && bare == reported
	}
	return false
}

func isChallengePayload(body map[string]any) (any, bool) {
	val, exists := body["challenge"]
	if !exists || val == nil {
		return nil, false
	}
	for _, k := range []string{"status", "state", "task", "data"} {
		if _, has := body[k]; has {
			return nil, false
		}
	}
	switch v := val.(type) {
	case string:
		if len(v) > 64 {
			return nil, false
		}
		return v, true
	case float64, int, int64, uint64, json.Number:
		return v, true
	default:
		return nil, false
	}
}

// HandleVendorCallback handles POST /api/v1/relay/vendor-callback/:id and the
// path-param-free fallback POST /api/v1/relay/vendor-callback (public webhook).
// Verifies HMAC bound to (task_id, safety_identifier), binds upstream_task_id
// atomically when missing (ambiguous submit timeout / missing id), and advances/settles the task.
func (s *Service) HandleVendorCallback(c *gin.Context) {
	sig := strings.TrimSpace(c.Query("sig"))
	if len(s.CallbackSecret) == 0 {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "callback verification unavailable"})
		return
	}

	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, maxVendorCallbackBodySize+1))
	if err != nil || len(raw) > maxVendorCallbackBodySize {
		c.JSON(http.StatusBadRequest, gin.H{"error": "failed to read callback body"})
		return
	}
	body, err := decodeTaskObject(raw)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid json callback payload"})
		return
	}

	bodySID := extractJSONString(body, "safety_identifier")
	hdrSID := strings.TrimSpace(c.GetHeader("X-Safety-Identifier"))
	taskID := strings.TrimSpace(c.Param("id"))
	if taskID == "" {
		taskID = ParseTaskIDFromSafetyIdentifier(cmp.Or(bodySID, hdrSID))
	}
	chVal, isChallenge := isChallengePayload(body)
	if isChallenge && taskID == "" {
		c.JSON(http.StatusOK, gin.H{"challenge": chVal})
		return
	}
	if taskID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid task id"})
		return
	}

	var t Task
	if err := s.DB.WithContext(c.Request.Context()).Where("task_id = ?", taskID).First(&t).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "task not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "task lookup failed"})
		return
	}

	if t.WorkflowVersion == 2 {
		s.handleWorkflowCallback(c, &t, raw, body)
		return
	}
	meta := parseTaskRequestMeta(t.RequestMetaJSON)
	if !VerifyVendorCallbackSig(t.TaskID, meta.SafetyIdentifier, s.CallbackSecret, sig) {
		c.JSON(http.StatusForbidden, gin.H{"error": "invalid callback signature"})
		return
	}
	if isChallenge {
		c.JSON(http.StatusOK, gin.H{"challenge": chVal})
		return
	}

	if t.Provider == "midjourney" && !normalizeMJIdentity(raw, body, "") {
		taskErr(c, http.StatusBadRequest, "invalid upstream task id")
		return
	}
	upstreamID, valid := receiptTaskID(body, t.Provider)
	if !valid {
		taskErr(c, http.StatusBadRequest, "invalid upstream task id")
		return
	}
	if t.UpstreamTaskID == "" {
		upstreamID = callbackTaskID(meta, upstreamID)
		if t.Status == StatusSucceeded || t.Status == StatusFailed || t.Status == StatusCancelled {
			c.JSON(http.StatusOK, gin.H{"status": "ok"})
			return
		}
		if upstreamID == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "upstream task id required to bind unbound task"})
			return
		}
		if meta.SafetyIdentifier != "" {
			if bodySID == "" && hdrSID == "" {
				c.JSON(http.StatusForbidden, gin.H{"error": "safety_identifier required to bind unbound task"})
				return
			}
			if bodySID != "" && subtle.ConstantTimeCompare([]byte(bodySID), []byte(meta.SafetyIdentifier)) != 1 {
				c.JSON(http.StatusForbidden, gin.H{"error": "safety_identifier mismatch"})
				return
			}
			if hdrSID != "" && subtle.ConstantTimeCompare([]byte(hdrSID), []byte(meta.SafetyIdentifier)) != 1 {
				c.JSON(http.StatusForbidden, gin.H{"error": "safety_identifier mismatch"})
				return
			}
			if meta.SafetyIdentifierAuto {
				if embedded := ParseTaskIDFromSafetyIdentifier(cmp.Or(bodySID, hdrSID)); embedded != t.TaskID {
					c.JSON(http.StatusForbidden, gin.H{"error": "safety_identifier task binding mismatch"})
					return
				}
			}
		}
	} else {
		if upstreamID != "" && !upstreamTaskIDMatches(t.UpstreamTaskID, upstreamID) {
			c.JSON(http.StatusForbidden, gin.H{"error": "upstream task id mismatch"})
			return
		}
		if meta.SafetyIdentifier != "" {
			if bodySID != "" && subtle.ConstantTimeCompare([]byte(bodySID), []byte(meta.SafetyIdentifier)) != 1 {
				c.JSON(http.StatusForbidden, gin.H{"error": "safety_identifier mismatch"})
				return
			}
			if hdrSID != "" && subtle.ConstantTimeCompare([]byte(hdrSID), []byte(meta.SafetyIdentifier)) != 1 {
				c.JSON(http.StatusForbidden, gin.H{"error": "safety_identifier mismatch"})
				return
			}
			if bodySID == "" && hdrSID == "" {
				if upstreamID == "" {
					c.JSON(http.StatusForbidden, gin.H{"error": "safety_identifier missing"})
					return
				}
				if s.Log != nil {
					s.Log.Warn("ark vendor callback omitted safety_identifier; verified via hmac sig and upstream_task_id", "task", t.TaskID)
				}
			}
		}
	}

	if t.Status == StatusSucceeded || t.Status == StatusFailed || t.Status == StatusCancelled {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
		return
	}

	var loadedCh *relay.Channel
	chLoaded := false
	loadChannel := func() *relay.Channel {
		if chLoaded {
			return loadedCh
		}
		chLoaded = true
		ch := &relay.Channel{}
		if err := s.DB.WithContext(c.Request.Context()).First(ch, t.ChannelID).Error; err != nil {
			return nil
		}
		if t.ChannelConfigID != 0 {
			relay.HydrateChannelConfig(s.DB.WithContext(c.Request.Context()), ch, t.ChannelConfigID)
		}
		loadedCh = ch
		return loadedCh
	}

	fwd := s.resolveTaskForwardByEID(c.Request.Context(), t.ForwardRuleEID, t.Model)
	if fwd == nil {
		if ch := loadChannel(); ch != nil {
			fwd = forward.InferVideoForwardFromBaseURL(ch.BaseURL)
		}
	}
	ad, aerr := adaptorForTask(t.Provider, fwd)
	if aerr != nil || !s.acceptsNativeTask(c.Request.Context(), t.OrgID, t.APIKeyID, t.TaskID) {
		if t.UpstreamTaskID == "" {
			denyUnavailable(c)
			return
		}
		s.Wake()
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
		return
	}
	res, perr := parseCallbackResult(ad, raw, cmp.Or(t.UpstreamTaskID, upstreamID))
	if perr != nil {
		if t.UpstreamTaskID == "" {
			taskErr(c, http.StatusBadRequest, "unrecognized callback")
			return
		}
		s.Wake()
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
		return
	}
	if t.UpstreamTaskID == "" {
		if err := s.bindLegacy(c.Request.Context(), &t, upstreamID, t.BillingDetail, true); err != nil {
			switch {
			case errors.Is(err, errRemoteConflict):
				c.JSON(http.StatusConflict, gin.H{"error": errRemoteConflict.Error()})
			case errors.Is(err, errStaleRun):
				c.JSON(http.StatusOK, gin.H{"status": "ok"})
			default:
				c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to bind upstream task id"})
			}
			return
		}
		meta = parseTaskRequestMeta(t.RequestMetaJSON)
	}
	// Cascade stage-1 callbacks only wake the poller; client receives final stage-2 result on completion.
	if meta.Cascade != nil && !meta.Cascade.SkipS2 {
		s.Wake()
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
		return
	}

	switch res.Status {
	case StatusRunning:
		if t.Status == StatusQueued {
			now := s.Now()
			upd := s.DB.Model(&Task{}).Where("id = ? AND status = ?", t.ID, StatusQueued).
				Updates(map[string]any{"status": StatusRunning, "started_at": now})
			if upd.Error == nil && upd.RowsAffected == 1 {
				t.Status = StatusRunning
				t.StartedAt = &now
				s.deliverClientCallback(&t)
			}
		}
	case StatusSucceeded:
		if res.ResultURL == "" && res.ResultRef != "" {
			if fetcher, ok := ad.(ResultFetcher); ok {
				if ch := loadChannel(); ch != nil {
					if fetchedURL, ferr := s.fetchArtifactURL(c.Request.Context(), &t, ch, fetcher, res.ResultRef); ferr == nil && fetchedURL != "" {
						res.ResultURL = fetchedURL
					}
				}
			}
		}
		if res.ResultURL != "" || t.PricePerCallUSD.IsPositive() {
			s.settleSuccess(&t, res)
		} else {
			s.Wake()
		}
	case StatusFailed:
		s.settleFailure(&t, res.FailReason, true)
	case StatusCancelled:
		s.settleCancel(&t, "cancelled upstream")
	}
	if t.transitionErr != nil && !errors.Is(t.transitionErr, errStaleRun) {
		// Only acknowledge a durable terminal transition. The same receipt
		// can be retried after ledger, quota or billing evidence is restored.
		denyUnavailable(c)
		return
	}

	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

func (s *Service) callbackHTTPClient() *http.Client {
	if s.CallbackClient != nil {
		return s.CallbackClient
	}
	return relay.NewGuardedClient(clientCallbackTimeout, relay.AllowPrivateFromDB(s.DB))
}

func buildClientCallbackPayload(t *Task, meta *taskRequestMeta) map[string]any {
	lowPath := strings.ToLower(strings.TrimSpace(meta.InboundPath))
	switch {
	case strings.Contains(lowPath, "/contents/generations/tasks"):
		return forward.WrapVolcengineQuery(taskToOfficialView(t))
	case strings.Contains(lowPath, "/ent/v2/"):
		return forward.WrapViduQuery(taskToOfficialView(t))
	case strings.Contains(lowPath, "/v2/video_generation"):
		return forward.WrapMiniMaxV2Query(taskToOfficialView(t))
	case strings.HasPrefix(lowPath, "/api/v1/tools/"):
		return mediaKitResponse(t, meta)
	case t.dashScopeImage():
		return dashScopeImageQuery(t)
	case lowPath == relay.DashScopeVideo || lowPath == relay.DashScopeImageVideo:
		return forward.WrapDashScopeQuery(taskToOfficialView(t))
	case strings.Contains(lowPath, "/text-to-video/") || strings.Contains(lowPath, "/image-to-video/") || strings.Contains(lowPath, "/omni-video/"):
		return forward.WrapKlingV3Query([]forward.OfficialTaskView{taskToOfficialView(t)})
	case strings.HasPrefix(lowPath, "/mj/"):
		status := "IN_PROGRESS"
		switch t.Status {
		case StatusQueued:
			status = "NOT_START"
		case StatusSucceeded:
			status = "SUCCESS"
		case StatusFailed:
			status = "FAILURE"
		case StatusCancelled:
			status = "CANCEL"
		}
		return taskToOfficialView(t).WithState(map[string]any{
			"id":         t.TaskID,
			"action":     strings.ToUpper(strings.TrimPrefix(strings.ToLower(t.Model), mjModelPrefix)),
			"status":     status,
			"imageUrl":   t.ResultURL,
			"failReason": t.FailReason,
			"submitTime": t.SubmittedAt.UnixMilli(),
		})
	default:
		return buildOpenAITaskMap(t)
	}
}

func (s *Service) orgWebhookSecret(orgID uint64) string {
	if s.DB == nil || s.Keyring == nil || orgID == 0 {
		return ""
	}
	var row struct {
		WebhookSecretEnc string `gorm:"column:notify_webhook_secret_enc"`
	}
	if err := s.DB.Table("organizations").Select("notify_webhook_secret_enc").Where("id = ?", orgID).Take(&row).Error; err != nil {
		return ""
	}
	if row.WebhookSecretEnc == "" {
		return ""
	}
	secret, err := s.Keyring.Decrypt(row.WebhookSecretEnc)
	if err != nil {
		return ""
	}
	return secret
}

// deliverClientCallback dispatches the sanitized terminal task payload to the client's
// stored callback_url. Invoked exclusively by the CAS winner in settleSuccess/settleTerminalRelease.
func (s *Service) deliverClientCallback(t *Task) {
	if t == nil {
		return
	}
	meta := parseTaskRequestMeta(t.RequestMetaJSON)
	targetURL := strings.TrimSpace(meta.ClientCallbackURL)
	if targetURL == "" {
		return
	}
	event := "task.failed"
	switch t.Status {
	case StatusRunning:
		event = "task.running"
	case StatusSucceeded:
		event = "task.completed"
	case StatusCancelled:
		event = "task.cancelled"
	}
	payloadMap := buildClientCallbackPayload(t, meta)
	payloadBytes, err := json.Marshal(payloadMap)
	if err != nil {
		return
	}
	taskID := t.TaskID
	safetyID := meta.SafetyIdentifier
	ts := fmt.Sprintf("%d", s.Now().Unix())
	sigHeader := ""
	if secret := s.orgWebhookSecret(t.OrgID); secret != "" {
		mac := hmac.New(sha256.New, []byte(secret))
		_, _ = mac.Write([]byte(ts + "."))
		_, _ = mac.Write(payloadBytes)
		sigHeader = "t=" + ts + ",v1=" + hex.EncodeToString(mac.Sum(nil))
	}
	client := s.callbackHTTPClient()
	log := s.Log

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), clientCallbackTimeout)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(payloadBytes))
		if err != nil {
			if log != nil {
				log.Warn("client callback request build failed", "task", taskID)
			}
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "laiai-callback/1")
		req.Header.Set("X-Task-Id", taskID)
		req.Header.Set("X-Event", event)
		req.Header.Set("X-LAIAI-Timestamp", ts)
		if safetyID != "" {
			req.Header.Set("X-Safety-Identifier", safetyID)
		}
		if sigHeader != "" {
			req.Header.Set("X-LAIAI-Signature", sigHeader)
		}
		resp, err := client.Do(req)
		if err != nil {
			if log != nil {
				log.Warn("client callback delivery failed", "task", taskID)
			}
			return
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	}()
}
