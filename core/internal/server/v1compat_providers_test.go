package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/laiai/laiai-next/core/internal/forward"
)

func TestV1ChannelConfigProviders(t *testing.T) {
	srv, db := setupRelayServer(t)
	token, _, _ := registerAdminWithOrg(t, srv, db, "provider-list@example.test", "ProviderList")
	const url = "/api/v1/channel-configs/providers"
	check := func(method, suffix string, body any, want int) []byte {
		t.Helper()
		w, _ := srv.do(t, method, url+suffix, token, body)
		if w.Code != want {
			t.Fatalf("%s %s got %d, want %d: %s", method, suffix, w.Code, want, w.Body.String())
		}
		return w.Body.Bytes()
	}
	read := func(count int) []forward.ChannelCategory {
		t.Helper()
		var items []forward.ChannelCategory
		if err := json.Unmarshal(check("GET", "", nil, 200), &items); err != nil || len(items) != count {
			t.Fatalf("want %d providers, got %+v: %v", count, items, err)
		}
		return items
	}
	name := func(val string) map[string]any { return map[string]any{"name": val, "sort_order": 0, "is_active": 0} }
	read(5)
	check("POST", "", name("  Coastal  "), 201)
	if items := read(6); items[0].Name != "Coastal" || items[0].ID != 6 || items[0].IsActive != 0 || items[5].Name != "newapi" {
		t.Fatalf("order, visibility or defaults lost: %+v", items)
	}
	check("PUT", "/6", name("NEWAPI"), 409)
	check("POST", "", name("coASTal"), 409)
	check("POST", "", name(" \t"), 400)
	check("POST", "", name(strings.Repeat("甲", 65)), 400)
	check("PUT", "/0", name("Invalid"), 400)
	check("PUT", "/24", name("Missing"), 404)
	check("DELETE", "/oops", nil, 400)
	check("DELETE", "/35", nil, 404)
	check("PUT", "/6", name("Local"), 200)
	if err := db.Exec("INSERT INTO channel_configs(name,provider_type) VALUES ('QA','Local')").Error; err != nil {
		t.Fatal(err)
	}
	check("PUT", "/6", map[string]any{"name": "Local", "is_active": 1, "sort_order": 9}, 200)
	check("PUT", "/6", name("Edited"), 409)
	check("DELETE", "/6", nil, 409)
	check("DELETE", "/3", nil, 200)
	if items := read(5); items[4].Name != "Local" || items[4].IsActive != 1 || items[2].ID != 4 {
		t.Fatalf("stale list: %+v", items)
	}
}

func TestCategoryGuardChecksConfigReferences(t *testing.T) {
	srv, db := setupRulesAdminTest(t)
	token, _, _ := registerAdminWithOrg(t, srv, db, "cfg-category@example.test", "ConfigCategory")
	if err := db.Exec("INSERT INTO channel_categories(id,name) VALUES (7,'Spare'),(27,'Main'),(71,'Alt')").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO channel_configs(name,category_id,category_ids_json) VALUES ('Fake',27,'[11, 71]')").Error; err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id   string
		want int
	}{{"27", 409}, {"71", 409}, {"7", 200}} {
		w, _ := srv.do(t, "DELETE", "/api/v1/channel-categories/"+tc.id, token, nil)
		if w.Code != tc.want {
			t.Errorf("id %s: got %d, want %d", tc.id, w.Code, tc.want)
		}
	}
}
