package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// Catalog data is local. A dependency outage is exercised on the disposable
// PG schema instead of fabricating an upstream exchange for a local read.
func TestE05HostCatalog(t *testing.T) {
	hostProofOptIn(t)
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		w.WriteHeader(500)
	}))
	t.Cleanup(up.Close)
	r := newMediaRig(t, up.URL, 300)
	base := up.URL + "/v1"
	setupChannelAndPrice(t, r.app, base)
	configureInventory(t, r.app, r.org, base, true)
	before := hostLedger(t, r)
	for _, scenario := range []string{"success", "unauthorized", "unsupported", "upstream_failure"} {
		t.Run(scenario, func(t *testing.T) {
			key := r.key
			if scenario == "unauthorized" {
				key = ""
			}
			if scenario == "unsupported" {
				mediaSQL(t, r.db, "UPDATE channels SET status=0")
			}
			app := mediaServer(t, r.peer, "gateway")
			if scenario == "upstream_failure" {
				// Only the test schema, always restore it before teardown.
				mediaSQL(t, r.db, "ALTER TABLE channels RENAME TO host_catalog_unavailable")
				defer mediaSQL(t, r.db, "ALTER TABLE host_catalog_unavailable RENAME TO channels")
			}
			exerciseVendorIngress(t, app, func(t *testing.T, target string) {
				transport := hostPlane(t)
				for _, ref := range []string{"/v1/models", "/v1/models/:model", "/v1beta/models", "/v1beta/openai/models"} {
					detail := ref == "/v1/models/:model"
					gem := ref == "/v1beta/models"
					path := ref
					if detail {
						path = "/v1/models/test-model"
					}
					code, raw := hostSend(t, target, "GET", path, key, "", nil)
					var doc struct {
						ID     string                               `json:"id"`
						Data   []struct{ ID, Object string }        `json:"data"`
						Models []struct{ Name, BaseModelID string } `json:"models"`
						Error  json.RawMessage                      `json:"error"`
					}
					if json.Unmarshal(raw, &doc) != nil || calls.Load() != 0 || hostLedger(t, r) != before {
						t.Fatalf("catalog side effect %s", path)
					}
					want, result := 200, "visible_model"
					switch scenario {
					case "unauthorized":
						want, result = 401, "no_dispatch"
					case "unsupported":
						result = "hidden"
						if detail {
							want = 404
						}
					case "upstream_failure":
						want, result = 503, "catalog_unavailable"
					}
					if code != want || (code >= 400) != (len(doc.Error) > 0) {
						t.Fatalf("%s got %d expected %d", ref, code, want)
					}
					if code == 200 {
						found := detail && doc.ID == "test-model"
						if !detail {
							if gem && (doc.Models == nil || doc.Data != nil) || !gem && (doc.Data == nil || doc.Models != nil) {
								t.Fatalf("catalog dialect %s", path)
							}
							for _, entry := range doc.Data {
								if entry.ID == "hidden-model" || entry.Object != "model" {
									t.Fatal("invalid catalog visibility")
								}
								found = found || entry.ID == "test-model"
							}
							for _, entry := range doc.Models {
								if entry.BaseModelID == "hidden-model" || entry.BaseModelID == "" || entry.Name != "models/"+entry.BaseModelID {
									t.Fatal("invalid Gemini catalog")
								}
								found = found || entry.BaseModelID == "test-model"
							}
						}
						if found != (scenario == "success") {
							t.Fatalf("%s visibility mismatch on %s", ref, scenario)
						}
					}
					hostProof{transport, "GET", ref, "catalog", scenario, code, result, 0, 0, 0}.emit(t)
				}
			})
		})
	}
}
