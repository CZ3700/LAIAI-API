package objectstore

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type rewriteHostTransport struct {
	base http.RoundTripper
	host string
}

func (rt rewriteHostTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.URL.Scheme = "https"
	clone.URL.Host = rt.host
	return rt.base.RoundTrip(clone)
}

func mockTLSClient(srv *httptest.Server) *http.Client {
	c := srv.Client()
	c.Transport = rewriteHostTransport{
		base: c.Transport,
		host: strings.TrimPrefix(srv.URL, "https://"),
	}
	return c
}

func TestObjectFileSize(t *testing.T) {
	for _, kind := range []string{"tos", "cos"} {
		t.Run(kind, func(t *testing.T) {
			origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodHead || r.Header.Get("Authorization") == "" {
					t.Error("expected signed HEAD")
					w.WriteHeader(403)
					return
				}
				switch r.URL.Path {
				case "/video/test.mp4":
					w.Header().Set("Content-Length", "729")
				case "/video/missing.mp4":
					w.WriteHeader(404)
				case "/video/unknown.mp4":
					w.WriteHeader(200)
				default:
					w.WriteHeader(403)
				}
			}))
			defer origin.Close()
			store, ok := FromSettings(StorageSettings{DefaultProvider: kind, TOSAccessKey: "ak", TOSSecretKey: "sk", TOSRegion: "cn-beijing", TOSEndpoint: "https://tos-cn-beijing.volces.com", TOSBucket: "demo",
				COSSecretID: "sid", COSSecretKey: "skey", COSEndpoint: "https://cos.ap-guangzhou.myqcloud.com", COSRegion: "ap-guangzhou", COSBucket: "demo-1250000000"})
			if !ok {
				t.Fatal("missing fixture")
			}
			store.SetHTTPClient(mockTLSClient(origin))
			if n, err := store.FileSize(t.Context(), "video/test.mp4"); err != nil || n != 729 {
				t.Fatalf("size=%d err=%v", n, err)
			}
			if _, err := store.FileSize(t.Context(), "video/missing.mp4"); err != ErrObjectNotFound {
				t.Errorf("missing: %v", err)
			}
			for _, name := range []string{"unknown", "forbidden"} {
				if _, err := store.FileSize(t.Context(), "video/"+name+".mp4"); err == nil || err == ErrObjectNotFound {
					t.Errorf("%s error=%v", name, err)
				}
			}
		})
	}
}

func TestKeysURLsAndHelpers(t *testing.T) {
	store, ok := FromSettings(StorageSettings{
		DefaultProvider: "tos",
		TOSAccessKey:    "ak",
		TOSSecretKey:    "sk",
		TOSEndpoint:     "https://tos-cn-beijing.volces.com",
		TOSRegion:       "cn-beijing",
		TOSBucket:       "my-bucket",
		TOSPathPrefix:   "/laiai-prod/",
		TOSCustomDomain: "https://cdn.example.com/",
	})
	if !ok {
		t.Fatal("expected valid TOS store")
	}
	if got := store.SiteKey(SiteFolderSettings, "/logo_1.png"); got != "laiai-prod/settings/logo_1.png" {
		t.Fatalf("SiteKey = %q", got)
	}
	kycKey := store.UserKey("1000012345", UserFolderKYC, "id_doc_front_1.png")
	if kycKey != "laiai-prod/users/1000012345/kyc/id_doc_front_1.png" {
		t.Fatalf("UserKey = %q", kycKey)
	}
	url := store.FileURL(kycKey)
	if url != "https://cdn.example.com/laiai-prod/users/1000012345/kyc/id_doc_front_1.png" {
		t.Fatalf("FileURL = %q", url)
	}
	if extracted, ok := store.ExtractObjectKey(url); !ok || extracted != kycKey {
		t.Fatalf("ExtractObjectKey = (%q, %v), want %q", extracted, ok, kycKey)
	}
	if extracted, ok := store.ExtractObjectKey("https://my-bucket.tos-cn-beijing.volces.com/" + kycKey); !ok || extracted != kycKey {
		t.Fatalf("ExtractObjectKey official fallback = (%q, %v)", extracted, ok)
	}
	if ext := UploadExt("id_card.PDF", "jpg"); ext != "pdf" {
		t.Fatalf("UploadExt = %q, want pdf", ext)
	}
	if ext := UploadExt("bad.verylongextension", "png"); ext != "png" {
		t.Fatalf("UploadExt fallback = %q, want png", ext)
	}
	if got := SanitizeToken("front$#1-a", "doc", 12); got != "front1-a" {
		t.Fatalf("SanitizeToken = %q", got)
	}
	if _, ok := FromSettings(StorageSettings{DefaultProvider: "none"}); ok {
		t.Fatal("default_provider=none must return false")
	}
}

func TestTOSPathStyleAndRoundTrip(t *testing.T) {
	var mu sync.Mutex
	objects := map[string][]byte{}
	var seenAuth, seenACL string

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodGet:
			if r.Header.Get("Authorization") == "" || !strings.HasPrefix(r.Header.Get("Authorization"), "TOS4-HMAC-SHA256 ") {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Buckets":[{"Name":"my.dotted.bucket","Location":"cn-beijing","ExtranetEndpoint":"tos-cn-beijing.volces.com","IntranetEndpoint":"tos-cn-beijing.ivolces.com"}]}`))
		case http.MethodPut:
			seenAuth = r.Header.Get("Authorization")
			seenACL = r.Header.Get("x-tos-acl")
			b, _ := io.ReadAll(r.Body)
			objects[r.URL.Path] = b
			w.WriteHeader(http.StatusOK)
		case http.MethodDelete:
			delete(objects, r.URL.Path)
			w.WriteHeader(http.StatusNotFound) // 404 is treated as idempotent success
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()

	client := mockTLSClient(srv)
	buckets, err := ListBucketsAuto(context.Background(), client, ListBucketsQuery{
		Provider:     "tos",
		TOSAccessKey: "ak-live",
		TOSSecretKey: "••••••••",
	}, "saved-ak", "saved-sk", "", "")
	if err != nil {
		t.Fatalf("ListBucketsAuto TOS: %v", err)
	}
	if len(buckets) != 1 || buckets[0].Name != "my.dotted.bucket" || buckets[0].Location != "cn-beijing" {
		t.Fatalf("unexpected TOS buckets: %+v", buckets)
	}

	store, ok := FromSettings(StorageSettings{
		DefaultProvider: "tos",
		TOSAccessKey:    "ak-live",
		TOSSecretKey:    "sk-live",
		TOSEndpoint:     "https://tos-cn-beijing.volces.com",
		TOSRegion:       "cn-beijing",
		TOSBucket:       "my.dotted.bucket",
		TOSPathPrefix:   "prefix",
	})
	if !ok {
		t.Fatal("FromSettings TOS failed")
	}
	store.SetHTTPClient(client)
	msg, err := store.TestConnection(context.Background())
	if err != nil {
		t.Fatalf("TestConnection TOS: %v", err)
	}
	if !strings.Contains(msg, "prefix/_connection_test/") {
		t.Fatalf("unexpected TestConnection msg: %q", msg)
	}
	if !strings.HasPrefix(seenAuth, "TOS4-HMAC-SHA256 ") || seenACL != "default" {
		t.Fatalf("bad TOS headers auth=%q acl=%q", seenAuth, seenACL)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(objects) != 0 {
		t.Fatalf("probe file not cleaned up: %+v", objects)
	}
}

func TestCOSAndTOSXMLListBucketsAndRoundTrip(t *testing.T) {
	var seenCOSAuth string
	var mu sync.Mutex
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if strings.HasPrefix(r.Header.Get("Authorization"), "TOS4-HMAC-SHA256 ") {
			_, _ = w.Write([]byte(`<ListAllMyBucketsResult><Buckets><Bucket><Name>xml-bucket</Name><Location>cn-shanghai</Location><ExtranetEndpoint>tos-cn-shanghai.volces.com</ExtranetEndpoint></Bucket></Buckets></ListAllMyBucketsResult>`))
			return
		}
		seenCOSAuth = r.Header.Get("Authorization")
		if !strings.HasPrefix(seenCOSAuth, "q-sign-algorithm=sha1&") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch r.Method {
		case http.MethodGet:
			_, _ = w.Write([]byte(`<ListAllMyBucketsResult><Buckets><Bucket><Name>demo-1250000000</Name><Location>ap-guangzhou</Location></Bucket></Buckets></ListAllMyBucketsResult>`))
		case http.MethodPut, http.MethodDelete:
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()
	client := mockTLSClient(srv)

	tosBuckets, err := ListBucketsAuto(context.Background(), client, ListBucketsQuery{
		Provider:     "tos",
		TOSAccessKey: "ak",
		TOSSecretKey: "sk",
	}, "", "", "", "")
	if err != nil || len(tosBuckets) != 1 || tosBuckets[0].Name != "xml-bucket" || tosBuckets[0].Location != "cn-shanghai" {
		t.Fatalf("TOS XML ListBuckets = (%+v, %v)", tosBuckets, err)
	}

	cosBuckets, err := ListBucketsAuto(context.Background(), client, ListBucketsQuery{
		Provider:     "cos",
		COSSecretID:  "sid",
		COSSecretKey: "****",
	}, "", "", "saved-sid", "saved-skey")
	if err != nil || len(cosBuckets) != 1 || cosBuckets[0].ExtranetEndpoint != "https://cos.ap-guangzhou.myqcloud.com" || cosBuckets[0].IntranetEndpoint != "https://cos-internal.ap-guangzhou.tencentcos.cn" {
		t.Fatalf("COS ListBuckets = (%+v, %v)", cosBuckets, err)
	}

	store, ok := FromSettings(StorageSettings{
		DefaultProvider: "cos",
		COSSecretID:     "sid",
		COSSecretKey:    "skey",
		COSEndpoint:     "https://cos.ap-guangzhou.myqcloud.com",
		COSRegion:       "ap-guangzhou",
		COSBucket:       "demo-1250000000",
	})
	if !ok {
		t.Fatal("FromSettings COS failed")
	}
	store.SetHTTPClient(client)
	url, err := store.UploadFile(context.Background(), store.UserKey("1000099999", UserFolderKYC, "front.jpg"), []byte("img"), "image/jpeg", "")
	if err != nil {
		t.Fatalf("COS UploadFile: %v", err)
	}
	if url != "https://demo-1250000000.cos.ap-guangzhou.myqcloud.com/users/1000099999/kyc/front.jpg" {
		t.Fatalf("COS URL = %q", url)
	}
	if _, err := store.TestConnection(context.Background()); err != nil {
		t.Fatalf("COS TestConnection: %v", err)
	}
}

func TestPresignPutURLTOSAndCOS(t *testing.T) {
	tosStore, ok := FromSettings(StorageSettings{
		DefaultProvider: "tos",
		TOSAccessKey:    "ak-presign",
		TOSSecretKey:    "sk-presign",
		TOSEndpoint:     "https://tos-cn-beijing.volces.com",
		TOSRegion:       "cn-beijing",
		TOSBucket:       "pg-bucket",
		TOSPathPrefix:   "assets",
		TOSCustomDomain: "https://cdn.example.com",
	})
	if !ok {
		t.Fatal("expected valid TOS store")
	}
	key := tosStore.UserKey("100001", UserFolderPlayground, "uploads/clip 1.mp4")
	tosPut, err := tosStore.PresignPutURL(key, "video/mp4", 10*time.Minute)
	if err != nil {
		t.Fatalf("TOS PresignPutURL: %v", err)
	}
	if !strings.Contains(tosPut.UploadURL, "X-Tos-Algorithm=TOS4-HMAC-SHA256") ||
		!strings.Contains(tosPut.UploadURL, "X-Tos-Signature=") ||
		!strings.Contains(tosPut.UploadURL, "X-Tos-Expires=600") {
		t.Fatalf("unexpected TOS presign url: %s", tosPut.UploadURL)
	}
	if tosPut.Headers["Content-Type"] != "video/mp4" || tosPut.ExpiresIn != 600 {
		t.Fatalf("unexpected TOS presign meta: %+v", tosPut)
	}
	if !strings.HasPrefix(tosPut.FileURL, "https://cdn.example.com/assets/users/100001/playground/") {
		t.Fatalf("unexpected TOS FileURL: %s", tosPut.FileURL)
	}

	cosStore, ok := FromSettings(StorageSettings{
		DefaultProvider: "cos",
		COSSecretID:     "sid-presign",
		COSSecretKey:    "skey-presign",
		COSEndpoint:     "https://cos.ap-guangzhou.myqcloud.com",
		COSRegion:       "ap-guangzhou",
		COSBucket:       "pg-1250000000",
	})
	if !ok {
		t.Fatal("expected valid COS store")
	}
	cosKey := cosStore.UserKey("100001", UserFolderPlayground, "uploads/pic.png")
	cosPut, err := cosStore.PresignPutURL(cosKey, "image/png", 5*time.Minute)
	if err != nil {
		t.Fatalf("COS PresignPutURL: %v", err)
	}
	if !strings.Contains(cosPut.UploadURL, "q-sign-algorithm=sha1") ||
		!strings.Contains(cosPut.UploadURL, "q-ak=sid-presign") ||
		!strings.Contains(cosPut.UploadURL, "q-signature=") {
		t.Fatalf("unexpected COS presign url: %s", cosPut.UploadURL)
	}
	if cosPut.Headers["Content-Type"] != "image/png" || cosPut.ExpiresIn != 300 {
		t.Fatalf("unexpected COS presign meta: %+v", cosPut)
	}
}

func TestPresignGetURLAndResolveReadableURL(t *testing.T) {
	tosStore, ok := FromSettings(StorageSettings{
		DefaultProvider: "tos",
		TOSAccessKey:    "ak-get",
		TOSSecretKey:    "sk-get",
		TOSEndpoint:     "https://tos-cn-beijing.volces.com",
		TOSRegion:       "cn-beijing",
		TOSBucket:       "pg-bucket",
		TOSPathPrefix:   "assets",
	})
	if !ok {
		t.Fatal("expected valid TOS store")
	}
	key := tosStore.UserKey("100001", UserFolderPlayground, "works/img.png")
	plainURL := tosStore.FileURL(key)
	signed := tosStore.ResolveReadableURL("", plainURL, time.Hour)
	if !strings.Contains(signed, "X-Tos-Algorithm=TOS4-HMAC-SHA256") || !strings.Contains(signed, "X-Tos-Signature=") {
		t.Fatalf("expected signed TOS GET URL, got %s", signed)
	}
	extURL := "https://other.example.com/public.png"
	if got := tosStore.ResolveReadableURL("", extURL, time.Hour); got != extURL {
		t.Fatalf("expected external URL passthrough, got %s", got)
	}

	cosStore, ok := FromSettings(StorageSettings{
		DefaultProvider: "cos",
		COSSecretID:     "sid-get",
		COSSecretKey:    "skey-get",
		COSEndpoint:     "https://cos.ap-guangzhou.myqcloud.com",
		COSRegion:       "ap-guangzhou",
		COSBucket:       "pg-1250000000",
	})
	if !ok {
		t.Fatal("expected valid COS store")
	}
	cosKey := cosStore.UserKey("100001", UserFolderPlayground, "works/img.png")
	cosSigned := cosStore.ResolveReadableURL(cosKey, "", 30*time.Minute)
	if !strings.Contains(cosSigned, "q-sign-algorithm=sha1") || !strings.Contains(cosSigned, "q-signature=") {
		t.Fatalf("expected signed COS GET URL, got %s", cosSigned)
	}
}
