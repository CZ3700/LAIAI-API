package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
)

// The test key permits exactly these three sorted, priced models. Check the
// complete dialect so hidden models, duplicates and wrong owners cannot pass.
func hostCatalogMatches(raw []byte, ref string, enabled bool) bool {
	got, ok := hostObject(raw)
	if !ok {
		return false
	}
	items := []any{}
	if enabled {
		for _, model := range []struct{ id, owner string }{
			{"deepseek-fetch", "deepseek"}, {"deepseek-search", "deepseek"}, {"test-model", "openai"},
		} {
			entry := wireMap{"id": model.id, "object": "model", "created": json.Number("1719441600"), "owned_by": model.owner}
			if ref == "/v1beta/models" {
				entry = wireMap{"name": "models/" + model.id, "baseModelId": model.id, "displayName": model.id,
					"description": model.owner + " model", "supportedGenerationMethods": []any{"generateContent", "streamGenerateContent"}}
			}
			if ref == "/v1/models/:model" && model.id == "test-model" {
				return reflect.DeepEqual(got, entry)
			}
			items = append(items, entry)
		}
	}
	if ref == "/v1beta/models" {
		return reflect.DeepEqual(got, wireMap{"models": items})
	}
	return ref != "/v1/models/:model" && reflect.DeepEqual(got, wireMap{"object": "list", "data": items})
}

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
					path := ref
					if detail {
						path = "/v1/models/test-model"
					}
					code, raw := hostSend(t, target, "GET", path, key, "", nil)
					if calls.Load() != 0 || hostLedger(t, r) != before {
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
					if code != want || (code >= 400 && !hostError(raw)) {
						t.Fatalf("%s got %d expected %d", ref, code, want)
					}
					if code == 200 && !hostCatalogMatches(raw, ref, scenario == "success") {
						t.Fatalf("%s catalog mismatch on %s", ref, scenario)
					}
					hostProof{transport, "GET", ref, "catalog", scenario, code, result, 0, 0, 0}.emit(t)
				}
			})
		})
	}
}
