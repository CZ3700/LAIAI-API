package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"sync"
	"testing"

	"github.com/laiai/laiai-next/core/internal/identity"
)

type rewriteStorageTransport struct {
	base http.RoundTripper
	host string
}

func (rt rewriteStorageTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.URL.Scheme = "https"
	clone.URL.Host = rt.host
	return rt.base.RoundTrip(clone)
}

func postMultipart(t *testing.T, srv *gin999, path, token, fieldName, filename, contentType string, fileBytes []byte, extra map[string]string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range extra {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	hdr := make(textproto.MIMEHeader)
	hdr.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="%s"`, fieldName, filename))
	hdr.Set("Content-Type", contentType)
	part, err := mw.CreatePart(hdr)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(fileBytes); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, path, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	srv.engine.ServeHTTP(w, req)
	out := map[string]any{}
	if w.Body.Len() > 0 {
		_ = json.Unmarshal(w.Body.Bytes(), &out)
	}
	return w, out
}

func TestStorageSettingsAndKYCUploadE2E(t *testing.T) {
	srv, db := setupRelayServer(t)

	// Register superadmin and regular user.
	suTok, _, _ := registerAdminWithOrg(t, srv, db, "su-storage@example.com", "SuperStorage")
	srv.do(t, http.MethodPost, "/api/auth/register", "", map[string]string{
		"email": "alice-kyc@example.com", "password": "longenough1",
	})
	_, userLogin := srv.do(t, http.MethodPost, "/api/auth/login", "", map[string]string{
		"email": "alice-kyc@example.com", "password": "longenough1",
	})
	userTok, _ := userLogin["token"].(string)
	if userTok == "" {
		t.Fatalf("alice login returned empty token: %v", userLogin)
	}
	var alice identity.User
	if err := db.Where("email_canonical = ?", "alice-kyc@example.com").First(&alice).Error; err != nil {
		t.Fatalf("load alice: %v", err)
	}
	var su identity.User
	if err := db.Where("email_canonical = ?", "su-storage@example.com").First(&su).Error; err != nil {
		t.Fatalf("load su: %v", err)
	}

	// 1. Unconfigured storage rejects uploads with clear 400 guidance.
	wUnconfImg, outUnconfImg := postMultipart(t, srv, "/api/v1/settings/upload", suTok, "file", "logo.png", "image/png", []byte("\x89PNG\r\n\x1a\nfake"), map[string]string{"slot": "logo"})
	if wUnconfImg.Code != http.StatusBadRequest || !strings.Contains(fmt.Sprint(outUnconfImg["error"]), "对象存储") {
		t.Fatalf("unconfigured settings upload = %d %v", wUnconfImg.Code, outUnconfImg)
	}
	wUnconfKYC, outUnconfKYC := postMultipart(t, srv, "/api/v1/user/kyc/upload", userTok, "file", "id.jpg", "image/jpeg", []byte("\xff\xd8\xff\xe0fake"), map[string]string{"doc_field": "id_doc_front"})
	if wUnconfKYC.Code != http.StatusBadRequest || !strings.Contains(fmt.Sprint(outUnconfKYC["error"]), "对象存储") {
		t.Fatalf("unconfigured kyc upload = %d %v", wUnconfKYC.Code, outUnconfKYC)
	}

	// 2. Attach mock TLS object store backend.
	var mu sync.Mutex
	uploaded := map[string]string{}
	mockStore := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodGet:
			if !strings.HasPrefix(r.Header.Get("Authorization"), "TOS4-HMAC-SHA256 ") {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			_, _ = w.Write([]byte(`{"Buckets":[{"Name":"laiai-test","Location":"cn-beijing","ExtranetEndpoint":"tos-cn-beijing.volces.com","IntranetEndpoint":"tos-cn-beijing.ivolces.com"}]}`))
		case http.MethodPut:
			uploaded[r.URL.Path] = r.Header.Get("Content-Type")
			w.WriteHeader(http.StatusOK)
		case http.MethodDelete:
			delete(uploaded, r.URL.Path)
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer mockStore.Close()
	c := mockStore.Client()
	c.Transport = rewriteStorageTransport{
		base: c.Transport,
		host: strings.TrimPrefix(mockStore.URL, "https://"),
	}
	srv.srv.storageHTTPClient = c

	// 3. Save TOS storage settings -> SK encrypted at rest, AK plaintext, SK masked on GET.
	wSave, saveOut := srv.do(t, http.MethodPost, "/api/v1/settings/full", suTok, map[string]any{
		"storage": map[string]any{
			"default_provider": "tos",
			"tos_access_key":   "AK_TEST_123",
			"tos_secret_key":   "SK_SECRET_XYZ",
			"tos_endpoint":     "https://tos-cn-beijing.volces.com",
			"tos_region":       "cn-beijing",
			"tos_bucket":       "laiai-test",
			"tos_path_prefix":  "laiai-v2",
		},
	})
	if wSave.Code != http.StatusOK {
		t.Fatalf("save storage settings = %d %v", wSave.Code, saveOut)
	}
	stOut := saveOut["storage"].(map[string]any)
	if stOut["tos_access_key"] != "AK_TEST_123" {
		t.Fatalf("expected AK plaintext, got %v", stOut["tos_access_key"])
	}
	if stOut["tos_secret_key"] != secretMask {
		t.Fatalf("expected SK masked, got %v", stOut["tos_secret_key"])
	}
	rawStored := srv.srv.getSetting(v1StorageSettingsKey)
	if strings.Contains(rawStored, "SK_SECRET_XYZ") || !strings.Contains(rawStored, "enc:v1:") {
		t.Fatalf("expected encrypted SK in storage_settings, got %s", rawStored)
	}

	// Re-saving with empty/masked SK preserves the real encrypted SK.
	wResave, _ := srv.do(t, http.MethodPost, "/api/v1/settings/full", suTok, map[string]any{
		"storage": map[string]any{
			"tos_secret_key": secretMask,
			"tos_bucket":     "laiai-test",
		},
	})
	if wResave.Code != http.StatusOK {
		t.Fatalf("resave storage = %d", wResave.Code)
	}
	if got := srv.srv.loadSystemStorageSettings().TOSSecretKey; got != "SK_SECRET_XYZ" {
		t.Fatalf("expected saved SK preserved, got %q", got)
	}

	// 4. ListBuckets & TestConnection with masked SK fallback.
	wBkt, bktOut := srv.do(t, http.MethodPost, "/api/v1/settings/storage/buckets", suTok, map[string]any{
		"provider":       "tos",
		"tos_access_key": "AK_TEST_123",
		"tos_secret_key": "",
	})
	if wBkt.Code != http.StatusOK || bktOut["success"] != true || len(bktOut["buckets"].([]any)) != 1 {
		t.Fatalf("list buckets = %d %v", wBkt.Code, bktOut)
	}
	wTst, tstOut := srv.do(t, http.MethodPost, "/api/v1/settings/storage/test", suTok, map[string]any{
		"provider":         "tos",
		"default_provider": "tos",
		"tos_access_key":   "AK_TEST_123",
		"tos_secret_key":   "",
		"tos_endpoint":     "https://tos-cn-beijing.volces.com",
		"tos_region":       "cn-beijing",
		"tos_bucket":       "laiai-test",
		"tos_path_prefix":  "laiai-v2",
	})
	if wTst.Code != http.StatusOK || tstOut["success"] != true {
		t.Fatalf("storage test = %d %v", wTst.Code, tstOut)
	}

	// 5. Settings image upload (logo) + validation.
	wBadImg, _ := postMultipart(t, srv, "/api/v1/settings/upload", suTok, "file", "notes.txt", "text/plain", []byte("not image"), map[string]string{"slot": "logo"})
	if wBadImg.Code != http.StatusBadRequest {
		t.Fatalf("non-image settings upload = %d, want 400", wBadImg.Code)
	}
	wBigImg, _ := postMultipart(t, srv, "/api/v1/settings/upload", suTok, "file", "big.png", "image/png", make([]byte, (5<<20)+1), map[string]string{"slot": "logo"})
	if wBigImg.Code != http.StatusBadRequest {
		t.Fatalf("oversized settings upload = %d, want 400", wBigImg.Code)
	}
	wLogo, logoOut := postMultipart(t, srv, "/api/v1/settings/upload", suTok, "file", "logo.png", "image/png", []byte("\x89PNG\r\n\x1a\nlogo"), map[string]string{"slot": "logo"})
	if wLogo.Code != http.StatusOK {
		t.Fatalf("logo upload = %d %v", wLogo.Code, logoOut)
	}
	if key, _ := logoOut["object_key"].(string); !strings.HasPrefix(key, "laiai-v2/settings/logo_") || !strings.HasSuffix(key, ".png") {
		t.Fatalf("unexpected logo object_key: %q", key)
	}

	// 6. KYC uploads: admin on behalf of Alice, regular user ignoring spoofed target_user_id, PDF allowed, bad MIME & >12MB rejected.
	wAdminKYC, admKYCOut := postMultipart(t, srv, "/api/v1/user/kyc/upload", suTok, "file", "front.png", "image/png", []byte("\x89PNG\r\n\x1a\nfront"), map[string]string{
		"doc_field":      "id_doc_front",
		"target_user_id": fmt.Sprintf("%d", alice.ID),
	})
	if wAdminKYC.Code != http.StatusOK {
		t.Fatalf("admin kyc upload = %d %v", wAdminKYC.Code, admKYCOut)
	}
	if key, _ := admKYCOut["object_key"].(string); !strings.HasPrefix(key, "laiai-v2/users/"+alice.UID+"/kyc/id_doc_front_") {
		t.Fatalf("expected upload under alice UID %s, got %q", alice.UID, key)
	}

	wUserKYC, userKYCOut := postMultipart(t, srv, "/api/v1/user/kyc/upload", userTok, "file", "license.pdf", "application/pdf", []byte("%PDF-1.4 mock"), map[string]string{
		"doc_field":      "business_license",
		"target_user_id": fmt.Sprintf("%d", su.ID), // must be ignored for non-admin
	})
	if wUserKYC.Code != http.StatusOK {
		t.Fatalf("user kyc pdf upload = %d %v", wUserKYC.Code, userKYCOut)
	}
	if key, _ := userKYCOut["object_key"].(string); !strings.HasPrefix(key, "laiai-v2/users/"+alice.UID+"/kyc/business_license_") || !strings.HasSuffix(key, ".pdf") {
		t.Fatalf("non-admin must upload under own UID %s, got %q", alice.UID, key)
	}

	wBadKYC, _ := postMultipart(t, srv, "/api/v1/user/kyc/upload", userTok, "file", "evil.exe", "application/octet-stream", []byte("MZ"), map[string]string{"doc_field": "id_doc_front"})
	if wBadKYC.Code != http.StatusBadRequest {
		t.Fatalf("bad mime kyc upload = %d, want 400", wBadKYC.Code)
	}
	wBigKYC, _ := postMultipart(t, srv, "/api/v1/user/kyc/upload", userTok, "file", "big.pdf", "application/pdf", make([]byte, (12<<20)+1), map[string]string{"doc_field": "id_doc_front"})
	if wBigKYC.Code != http.StatusBadRequest {
		t.Fatalf("oversized kyc upload = %d, want 400", wBigKYC.Code)
	}

	// 7. Files larger than the 1MB control-plane body limit must succeed (1.5MB logo PNG, 2MB KYC PDF).
	png15 := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, (3<<19))...)
	wLogoLarge, logoLargeOut := postMultipart(t, srv, "/api/v1/settings/upload", suTok, "file", "large_logo.png", "image/png", png15, map[string]string{"slot": "logo"})
	if wLogoLarge.Code != http.StatusOK {
		t.Fatalf("1.5MB logo upload = %d %v", wLogoLarge.Code, logoLargeOut)
	}
	pdf2 := append([]byte("%PDF-1.4\n"), make([]byte, 2<<20)...)
	wKYCLarge, kycLargeOut := postMultipart(t, srv, "/api/v1/user/kyc/upload", userTok, "file", "large_license.pdf", "application/pdf", pdf2, map[string]string{"doc_field": "business_license"})
	if wKYCLarge.Code != http.StatusOK {
		t.Fatalf("2MB kyc pdf upload = %d %v", wKYCLarge.Code, kycLargeOut)
	}

	// 8. When credentials are saved but default_provider is "none", 1.5MB upload returns clear 400 mentioning 「设为默认」.
	wDisable, _ := srv.do(t, http.MethodPost, "/api/v1/settings/full", suTok, map[string]any{
		"storage": map[string]any{
			"default_provider": "none",
		},
	})
	if wDisable.Code != http.StatusOK {
		t.Fatalf("disable default_provider = %d", wDisable.Code)
	}
	wDisabledUp, disabledUpOut := postMultipart(t, srv, "/api/v1/settings/upload", suTok, "file", "large_logo.png", "image/png", png15, map[string]string{"slot": "logo"})
	if wDisabledUp.Code != http.StatusBadRequest {
		t.Fatalf("upload with default_provider=none = %d %v, want 400", wDisabledUp.Code, disabledUpOut)
	}
	if !strings.Contains(fmt.Sprint(disabledUpOut), "设为默认") {
		t.Fatalf("expected actionable message mentioning 设为默认, got %v", disabledUpOut)
	}
}
