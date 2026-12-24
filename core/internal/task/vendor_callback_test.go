package task

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"
)

func TestSafetyIdentifierValidationAndDerivation(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		val  string
		want bool
	}{
		{"valid simple", "user_123-abc:42", true},
		{"valid len 64", strings.Repeat("a", 64), true},
		{"empty", "", false},
		{"len 65", strings.Repeat("a", 65), false},
		{"space", "user 123", false},
		{"tab", "user\t123", false},
		{"non-ascii", "用户1", false},
		{"control", "abc\x00def", false},
	}
	for _, tc := range cases {
		if got := ValidateSafetyIdentifier(tc.val); got != tc.want {
			t.Errorf("%s (%q): ValidateSafetyIdentifier = %v, want %v", tc.name, tc.val, got, tc.want)
		}
	}

	secret := []byte("unit-test-callback-secret")
	uid := uint64(42)
	s1 := DeriveSafetyIdentifier(secret, 7, &uid, 99, "task_aaa111")
	s2 := DeriveSafetyIdentifier(secret, 7, &uid, 100, "task_bbb222")
	otherUID := uint64(43)
	sOtherUser := DeriveSafetyIdentifier(secret, 7, &otherUID, 99, "task_aaa111")
	sKeyFallback := DeriveSafetyIdentifier(secret, 7, nil, 99, "task_aaa111")
	sNoTask := DeriveSafetyIdentifier(secret, 7, &uid, 99, "")

	if !strings.HasPrefix(s1, "u_") || !strings.HasSuffix(s1, ":task_aaa111") || len(s1) > 64 || !ValidateSafetyIdentifier(s1) {
		t.Fatalf("unexpected derived safety_identifier: %q (len=%d)", s1, len(s1))
	}
	if len(sNoTask) != 26 || !strings.HasPrefix(sNoTask, "u_") || strings.Contains(sNoTask, ":") {
		t.Fatalf("unexpected user-only safety_identifier: %q", sNoTask)
	}
	prefix1, tid1, ok1 := strings.Cut(s1, ":")
	prefix2, tid2, ok2 := strings.Cut(s2, ":")
	if !ok1 || !ok2 || prefix1 != prefix2 || tid1 == tid2 {
		t.Fatalf("same org+user must share prefix with unique task id: %q vs %q", s1, s2)
	}
	if got := ParseTaskIDFromSafetyIdentifier(s1); got != "task_aaa111" {
		t.Fatalf("ParseTaskIDFromSafetyIdentifier(%q) = %q, want task_aaa111", s1, got)
	}
	if got := ParseTaskIDFromSafetyIdentifier("tenant1:user99"); got != "" {
		t.Fatalf("expected empty task id for non-auto identifier, got %q", got)
	}
	if s1 == sOtherUser || s1 == sKeyFallback {
		t.Fatalf("distinct users/keys must derive distinct safety_identifiers: %q %q %q", s1, sOtherUser, sKeyFallback)
	}
	if got := DeriveSafetyIdentifier(nil, 7, &uid, 99, "task_aaa111"); got != "" {
		t.Fatalf("empty secret must return empty id, got %q", got)
	}
}

func TestPublicCallbackBaseURLAndAmbiguousSubmitClassification(t *testing.T) {
	t.Parallel()

	for raw, want := range map[string]bool{
		"https://gw.laiai.ai":   true,
		"http://115.190.1.2:80": true,
		"http://localhost:8080": false,
		"http://127.0.0.1:8080": false,
		"http://10.0.0.5:8080":  false,
		"http://192.168.1.9":    false,
		"ftp://gw.laiai.ai":     false,
		"":                      false,
	} {
		if got := isPublicCallbackBaseURL(raw); got != want {
			t.Errorf("isPublicCallbackBaseURL(%q) = %v, want %v", raw, got, want)
		}
	}

	ambCases := []struct {
		name      string
		transport error
		parse     error
		want      bool
		reason    string
	}{
		{"missing task id", nil, ErrMissingUpstreamTaskID, true, "missing_task_id"},
		{"upstream 504", nil, &UpstreamStatusError{StatusCode: http.StatusGatewayTimeout}, true, "upstream_504"},
		{"upstream 500 not ambiguous", nil, &UpstreamStatusError{StatusCode: http.StatusInternalServerError}, false, ""},
		{"upstream 502 not ambiguous", nil, &UpstreamStatusError{StatusCode: http.StatusBadGateway}, false, ""},
		{"parse deadline exceeded", nil, context.DeadlineExceeded, true, "submit_timeout"},
		{"parse eof", nil, io.EOF, true, "submit_eof"},
		{"parse unexpected eof", nil, io.ErrUnexpectedEOF, true, "submit_eof"},
		{"parse conn reset", nil, syscall.ECONNRESET, true, "submit_conn_reset"},
		{"parse dial refused not ambiguous", nil, &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}, false, ""},
		{"parse plain error not ambiguous", nil, io.ErrClosedPipe, false, ""},
		{"deadline exceeded", context.DeadlineExceeded, nil, true, "submit_timeout"},
		{"eof", io.EOF, nil, true, "submit_eof"},
		{"unexpected eof", io.ErrUnexpectedEOF, nil, true, "submit_eof"},
		{"conn reset", syscall.ECONNRESET, nil, true, "submit_conn_reset"},
		{"dial refused not ambiguous", &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}, nil, false, ""},
		{"dns error not ambiguous", &net.DNSError{Err: "no such host"}, nil, false, ""},
	}
	for _, tc := range ambCases {
		got, reason := isAmbiguousArkSubmitErr(tc.transport, tc.parse)
		if got != tc.want || reason != tc.reason {
			t.Errorf("%s: got (%v, %q), want (%v, %q)", tc.name, got, reason, tc.want, tc.reason)
		}
	}
}

func TestVendorCallbackSignVerifyAndRewrite(t *testing.T) {
	t.Parallel()

	secret := []byte("callback-signing-secret")
	sig := SignVendorCallback("task_abc", "u_123456", secret)
	if len(sig) != 32 {
		t.Fatalf("sig len = %d, want 32", len(sig))
	}
	if !VerifyVendorCallbackSig("task_abc", "u_123456", secret, sig) {
		t.Fatal("valid signature failed verification")
	}
	if VerifyVendorCallbackSig("task_abc", "u_tampered", secret, sig) {
		t.Fatal("tampered safety_identifier must fail verification")
	}
	if VerifyVendorCallbackSig("task_other", "u_123456", secret, sig) {
		t.Fatal("tampered task_id must fail verification")
	}
	if VerifyVendorCallbackSig("task_abc", "u_123456", []byte("wrong-secret"), sig) {
		t.Fatal("wrong secret must fail verification")
	}
	if VerifyVendorCallbackSig("task_abc", "u_123456", secret, "short") {
		t.Fatal("short signature must fail verification")
	}

	builtURL := BuildSystemCallbackURL("https://gw.example.com/", "task_abc", "u_123456", secret)
	wantPrefix := "https://gw.example.com/api/v1/relay/vendor-callback/task_abc?sig="
	if !strings.HasPrefix(builtURL, wantPrefix) {
		t.Fatalf("builtURL = %q, want prefix %q", builtURL, wantPrefix)
	}

	body := map[string]any{
		"callback_url": "https://client.example.com/hook",
		"options": map[string]any{
			"callback_url": "https://client.example.com/opt-hook",
			"keep":         true,
		},
	}
	if got := ExtractClientCallbackURL(body); got != "https://client.example.com/hook" {
		t.Fatalf("ExtractClientCallbackURL root = %q", got)
	}
	RewriteUpstreamCallbackURL(body, builtURL)
	if body["callback_url"] != builtURL {
		t.Fatalf("root callback_url not rewritten: %v", body["callback_url"])
	}
	opts := body["options"].(map[string]any)
	if opts["callback_url"] != builtURL || opts["keep"] != true {
		t.Fatalf("options callback_url rewrite mismatch: %+v", opts)
	}

	// Empty system URL strips client callback URLs rather than leaking them upstream.
	RewriteUpstreamCallbackURL(body, "")
	if _, exists := body["callback_url"]; exists {
		t.Fatal("expected root callback_url stripped when systemURL empty")
	}
	optsAfter := body["options"].(map[string]any)
	if _, exists := optsAfter["callback_url"]; exists {
		t.Fatal("expected options.callback_url stripped when systemURL empty")
	}
	if optsAfter["keep"] != true {
		t.Fatal("non-callback options key must remain intact")
	}
}

func TestInferPublicBaseURLAndAntiSpoofing(t *testing.T) {
	t.Run("env override", func(t *testing.T) {
		t.Setenv("PUBLIC_API_URL", "https://public.laiai.test/")
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v3/contents/generations/tasks", nil)
		if got := InferPublicBaseURL(req, nil); got != "https://public.laiai.test" {
			t.Fatalf("got %q, want https://public.laiai.test", got)
		}
	})

	t.Run("blocks spoofed X-Forwarded-Host and downgrade Origin", func(t *testing.T) {
		t.Setenv("PUBLIC_API_URL", "")
		req := httptest.NewRequest(http.MethodPost, "https://api.example.com/api/v3/contents/generations/tasks", nil)
		req.Host = "api.example.com"
		req.Header.Set("X-Forwarded-Host", "evil.example.com")
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("Origin", "http://api.example.com")
		if got := InferPublicBaseURL(req, nil); got != "https://api.example.com" {
			t.Fatalf("got %q, want https://api.example.com", got)
		}
	})

	t.Run("preserves explicit port and userinfo defense", func(t *testing.T) {
		t.Setenv("PUBLIC_API_URL", "")
		req := httptest.NewRequest(http.MethodPost, "http://115.190.151.94:9000/v1/video/generations", nil)
		req.Host = "115.190.151.94:9000"
		req.Header.Set("X-Forwarded-Host", "115.190.151.94")
		req.Header.Set("X-Forwarded-Proto", "http")
		req.Header.Set("Origin", "https://115.190.151.94:9000@evil.com")
		if got := InferPublicBaseURL(req, nil); got != "http://115.190.151.94:9000" {
			t.Fatalf("got %q, want http://115.190.151.94:9000", got)
		}
	})

	t.Run("uses X-Forwarded-Port when host port stripped", func(t *testing.T) {
		resetBrowserOriginForTest()
		t.Cleanup(resetBrowserOriginForTest)
		t.Setenv("PUBLIC_API_URL", "")
		req := httptest.NewRequest(http.MethodPost, "http://115.190.151.94/v1/video/generations", nil)
		req.Host = "115.190.151.94"
		req.Header.Set("X-Forwarded-Port", "9000")
		req.Header.Set("X-Forwarded-Proto", "http")
		if got := InferPublicBaseURL(req, nil); got != "http://115.190.151.94:9000" {
			t.Fatalf("got %q, want http://115.190.151.94:9000", got)
		}
	})

	t.Run("NoteBrowserOrigin restores stripped port and resists poisoning", func(t *testing.T) {
		resetBrowserOriginForTest()
		t.Cleanup(resetBrowserOriginForTest)
		t.Setenv("PUBLIC_API_URL", "")

		// Valid browser origin with explicit non-standard port.
		browserReq := httptest.NewRequest(http.MethodGet, "http://115.190.151.94:9000/app", nil)
		browserReq.Host = "115.190.151.94"
		browserReq.Header.Set("Referer", "http://115.190.151.94:9000/admin/models")
		NoteBrowserOrigin(browserReq)

		// Poisoning attempts must be ignored.
		poisonUserinfo := httptest.NewRequest(http.MethodGet, "https://115.190.151.94/app", nil)
		poisonUserinfo.Host = "115.190.151.94"
		poisonUserinfo.Header.Set("Origin", "https://115.190.151.94:9999@evil.com")
		NoteBrowserOrigin(poisonUserinfo)

		poisonPort := httptest.NewRequest(http.MethodGet, "https://115.190.151.94/app", nil)
		poisonPort.Host = "115.190.151.94"
		poisonPort.Header.Set("X-Forwarded-Proto", "https")
		poisonPort.Header.Set("X-Forwarded-Port", "443")
		poisonPort.Header.Set("Origin", "https://115.190.151.94:65535")
		NoteBrowserOrigin(poisonPort)

		apiReq := httptest.NewRequest(http.MethodPost, "http://115.190.151.94/api/v3/contents/generations/tasks", nil)
		apiReq.Host = "115.190.151.94"
		apiReq.Header.Set("X-Forwarded-Proto", "http")
		if got := InferPublicBaseURL(apiReq, nil); got != "http://115.190.151.94:9000" {
			t.Fatalf("got %q, want http://115.190.151.94:9000", got)
		}
	})
}

func TestMultiVendorCallbackFieldsAndNestedIDs(t *testing.T) {
	t.Parallel()

	mjBody := map[string]any{"prompt": "cat", "notifyHook": "https://client.example.com/mj"}
	if got := ExtractClientCallbackURL(mjBody); got != "https://client.example.com/mj" {
		t.Fatalf("MJ notifyHook extract = %q", got)
	}
	RewriteUpstreamCallbackURL(mjBody, "https://gw.example.com/cb")
	if mjBody["notifyHook"] != "https://gw.example.com/cb" {
		t.Fatalf("MJ notifyHook rewrite = %v", mjBody["notifyHook"])
	}
	RewriteUpstreamCallbackURL(mjBody, "")
	if _, exists := mjBody["notifyHook"]; exists {
		t.Fatal("expected MJ notifyHook deleted when systemURL empty")
	}

	sunoBody := map[string]any{"prompt": "song", "callBackUrl": "https://client.example.com/suno"}
	if got := ExtractClientCallbackURL(sunoBody); got != "https://client.example.com/suno" {
		t.Fatalf("Suno callBackUrl extract = %q", got)
	}
	RewriteUpstreamCallbackURL(sunoBody, "https://gw.example.com/cb")
	if sunoBody["callBackUrl"] != "https://gw.example.com/cb" {
		t.Fatalf("Suno callBackUrl rewrite = %v", sunoBody["callBackUrl"])
	}
	RewriteUpstreamCallbackURL(sunoBody, "")
	if _, exists := sunoBody["callBackUrl"]; exists {
		t.Fatal("expected Suno callBackUrl deleted when systemURL empty")
	}

	cases := []struct {
		name string
		body map[string]any
		want string
	}{
		{"top id", map[string]any{"id": "cgt-1"}, "cgt-1"},
		{"minimax task.id", map[string]any{"task": map[string]any{"id": "mm-1"}}, "mm-1"},
		{"kling data.task_id", map[string]any{"data": map[string]any{"task_id": "k-1"}}, "k-1"},
		{"kling data array", map[string]any{"data": []any{map[string]any{"id": "k-arr-1"}}}, "k-arr-1"},
		{"dashscope output.task_id", map[string]any{"output": map[string]any{"task_id": "ds-1"}}, "ds-1"},
	}
	for _, tc := range cases {
		if got := extractCallbackUpstreamID(tc.body); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}

	if !upstreamTaskIDMatches("image2video:k-99", "k-99") {
		t.Fatal("legacy kling composite image2video:k-99 must match bare k-99")
	}
	if !upstreamTaskIDMatches("text2video:k-100", "k-100") {
		t.Fatal("legacy kling composite text2video:k-100 must match bare k-100")
	}
	if upstreamTaskIDMatches("image2video:k-99", "k-other") {
		t.Fatal("legacy kling composite must reject mismatched bare id")
	}
}

func TestSunoParseQuerySingleObjectAndBatch(t *testing.T) {
	t.Parallel()

	ad := sunoTask{}
	cases := []struct {
		name       string
		body       string
		wantStatus string
		wantURL    string
		wantFail   string
	}{
		{
			name:       "batch array",
			body:       `{"code":"success","data":[{"task_id":"1","status":"SUCCESS","data":[{"audio_url":"https://cdn.example.com/batch.mp3"}]}]}`,
			wantStatus: StatusSucceeded,
			wantURL:    "https://cdn.example.com/batch.mp3",
		},
		{
			name:       "single object data with clips",
			body:       `{"code":"success","data":{"task_id":"2","status":"complete","data":[{"audio_url":""},{"audio_url":"https://cdn.example.com/single-clip.mp3"}]}}`,
			wantStatus: StatusSucceeded,
			wantURL:    "https://cdn.example.com/single-clip.mp3",
		},
		{
			name:       "single object data with direct audio_url",
			body:       `{"code":"success","data":{"status":"SUCCESS","audio_url":"https://cdn.example.com/single-direct.mp3"}}`,
			wantStatus: StatusSucceeded,
			wantURL:    "https://cdn.example.com/single-direct.mp3",
		},
		{
			name:       "flat top-level with clips array",
			body:       `{"status":"SUCCESS","data":[{"audio_url":"https://cdn.example.com/flat-clip.mp3"}]}`,
			wantStatus: StatusSucceeded,
			wantURL:    "https://cdn.example.com/flat-clip.mp3",
		},
		{
			name:       "flat top-level with direct audio_url",
			body:       `{"status":"SUCCESS","audio_url":"https://cdn.example.com/flat-direct.mp3"}`,
			wantStatus: StatusSucceeded,
			wantURL:    "https://cdn.example.com/flat-direct.mp3",
		},
		{
			name:       "single object fail_reason overrides status",
			body:       `{"data":{"status":"IN_PROGRESS","fail_reason":"copyright rejected"}}`,
			wantStatus: StatusFailed,
			wantFail:   "copyright rejected",
		},
		{
			name:       "empty batch array stays running",
			body:       `{"code":"success","data":[]}`,
			wantStatus: StatusRunning,
		},
	}
	for _, tc := range cases {
		res, err := ad.ParseQuery(&http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(tc.body)),
		})
		if err != nil {
			t.Errorf("%s: unexpected error: %v", tc.name, err)
			continue
		}
		if res.Status != tc.wantStatus || res.ResultURL != tc.wantURL || res.FailReason != tc.wantFail {
			t.Errorf("%s: got %+v, want status=%q url=%q fail=%q", tc.name, res, tc.wantStatus, tc.wantURL, tc.wantFail)
		}
	}
}
