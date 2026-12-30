package server

import (
	"fmt"
	"net/http"
	"testing"
)

func TestPlayground2026M3WorkflowsCRUDAssetsAndIsolation(t *testing.T) {
	f, db := setupRelayServer(t)
	setupPG2026Tables(t, db)

	// Register User A & User B (separate orgs).
	f.do(t, http.MethodPost, "/api/auth/register", "", map[string]string{"email": "wfa@test.com", "password": "longenough1"})
	_, loginA := f.do(t, http.MethodPost, "/api/auth/login", "", map[string]string{"email": "wfa@test.com", "password": "longenough1"})
	tokA, _ := loginA["token"].(string)

	f.do(t, http.MethodPost, "/api/auth/register", "", map[string]string{"email": "wfb@test.com", "password": "longenough1"})
	_, loginB := f.do(t, http.MethodPost, "/api/auth/login", "", map[string]string{"email": "wfb@test.com", "password": "longenough1"})
	tokB, _ := loginB["token"].(string)

	// 1. public-config returns workflow enabled by default.
	wCfg, cfgOut := f.do(t, http.MethodGet, "/api/v1/playground-2026/public-config", tokA, nil)
	if wCfg.Code != http.StatusOK {
		t.Fatalf("public-config = %d %v", wCfg.Code, cfgOut)
	}
	navs, _ := cfgOut["user_nav_modules"].([]any)
	wfEnabled := false
	for _, item := range navs {
		m, _ := item.(map[string]any)
		if m["id"] == "workflow" && m["enabled"] == true {
			wfEnabled = true
			break
		}
	}
	if !wfEnabled {
		t.Fatalf("expected workflow nav module enabled by default, got %v", navs)
	}

	// 2. Create workflow with 3 nodes and 2 edges.
	canvas := map[string]any{
		"nodes": []any{
			map[string]any{"id": "n1", "type": "prompt", "x": 100, "y": 100},
			map[string]any{"id": "n2", "type": "ai_image", "x": 420, "y": 100},
			map[string]any{"id": "n3", "type": "preview", "x": 740, "y": 100},
		},
		"edges": []any{
			map[string]any{"id": "e1", "source": "n1", "target": "n2"},
			map[string]any{"id": "e2", "source": "n2", "target": "n3"},
		},
		"viewport": map[string]any{"x": 0, "y": 0, "zoom": 1},
	}
	wCreate, createOut := f.do(t, http.MethodPost, "/api/v1/playground-2026/workflows", tokA, map[string]any{
		"name":        "电商主图自动化流",
		"description": "文生图并预览输出",
		"canvas_data": canvas,
	})
	if wCreate.Code != http.StatusCreated {
		t.Fatalf("create workflow = %d %v", wCreate.Code, createOut)
	}
	wfID := uint64(createOut["id"].(float64))
	if createOut["uid"] == "" || createOut["node_count"].(float64) != 3 || createOut["edge_count"].(float64) != 2 {
		t.Fatalf("unexpected created workflow view: %v", createOut)
	}

	// 3. Patch pin + rename + update canvas.
	wPatch, patchOut := f.do(t, http.MethodPatch, fmt.Sprintf("/api/v1/playground-2026/workflows/%d", wfID), tokA, map[string]any{
		"name":      "电商主图工作流 v2",
		"is_pinned": 1,
	})
	if wPatch.Code != http.StatusOK || patchOut["name"] != "电商主图工作流 v2" || patchOut["is_pinned"].(float64) != 1 {
		t.Fatalf("patch workflow = %d %v", wPatch.Code, patchOut)
	}

	t.Run("compatible PUT preserves omitted fields", func(t *testing.T) {
		path := fmt.Sprintf("/api/v1/playground-2026/workflows/%d", wfID)
		w, out := f.do(t, http.MethodPut, path, tokA, map[string]string{"description": "Studio"})
		if w.Code != http.StatusOK || out["description"] != "Studio" || out["name"] != patchOut["name"] ||
			out["is_pinned"] != patchOut["is_pinned"] || out["canvas_data"] != patchOut["canvas_data"] {
			t.Fatal("workflow PUT changed the saved canvas, pin or name")
		}
	})

	// 4. List with query & pinned filter.
	wList, listOut := f.do(t, http.MethodGet, "/api/v1/playground-2026/workflows?q=电商&pinned=1", tokA, nil)
	if wList.Code != http.StatusOK || listOut["total"].(float64) != 1 {
		t.Fatalf("list workflows = %d %v", wList.Code, listOut)
	}

	// 5. Duplicate workflow.
	wDup, dupOut := f.do(t, http.MethodPost, fmt.Sprintf("/api/v1/playground-2026/workflows/%d/duplicate", wfID), tokA, nil)
	if wDup.Code != http.StatusCreated || dupOut["name"] != "电商主图工作流 v2 (副本)" || dupOut["is_pinned"].(float64) != 0 {
		t.Fatalf("duplicate workflow = %d %v", wDup.Code, dupOut)
	}
	dupID := uint64(dupOut["id"].(float64))

	// 6. Attach own asset & reject foreign asset silently.
	_, assetAOut := f.do(t, http.MethodPost, "/api/v1/playground-2026/assets/records", tokA, map[string]any{
		"source_type": "work",
		"media_type":  "image",
		"status":      "done",
		"file_name":   "wf-out.png",
		"file_url":    "https://example.com/wf-out.png",
	})
	assetAID := uint64(assetAOut["id"].(float64))

	_, assetBOut := f.do(t, http.MethodPost, "/api/v1/playground-2026/assets/records", tokB, map[string]any{
		"source_type": "work",
		"media_type":  "image",
		"status":      "done",
		"file_name":   "foreign.png",
		"file_url":    "https://example.com/foreign.png",
	})
	assetBID := uint64(assetBOut["id"].(float64))

	wAttach, attachOut := f.do(t, http.MethodPost, fmt.Sprintf("/api/v1/playground-2026/workflows/%d/assets", wfID), tokA, map[string]any{
		"asset_ids": []uint64{assetAID, assetBID},
	})
	if wAttach.Code != http.StatusOK || attachOut["attached"].(float64) != 1 {
		t.Fatalf("attach workflow assets expected 1 (ignoring foreign), got %d %v", wAttach.Code, attachOut)
	}

	// Idempotent re-attach should not error.
	wReAttach, _ := f.do(t, http.MethodPost, fmt.Sprintf("/api/v1/playground-2026/workflows/%d/assets", wfID), tokA, map[string]any{
		"asset_ids": []uint64{assetAID},
	})
	if wReAttach.Code != http.StatusOK {
		t.Fatalf("idempotent re-attach failed: %d", wReAttach.Code)
	}

	wGet, getOut := f.do(t, http.MethodGet, fmt.Sprintf("/api/v1/playground-2026/workflows/%d", wfID), tokA, nil)
	if wGet.Code != http.StatusOK {
		t.Fatalf("get workflow = %d %v", wGet.Code, getOut)
	}
	assets, _ := getOut["assets"].([]any)
	if len(assets) != 1 {
		t.Fatalf("expected 1 attached asset, got %v", assets)
	}

	workflowPath := fmt.Sprintf("/api/v1/playground-2026/workflows/%d", wfID)
	copyResp, copyOut := f.do(t, http.MethodPost, workflowPath+"/duplicate", tokA, nil)
	if copyResp.Code != http.StatusCreated || copyOut["asset_count"] != float64(1) {
		t.Fatalf("duplicate linked assets = %d, count %v", copyResp.Code, copyOut["asset_count"])
	}
	copyPath := fmt.Sprintf("/api/v1/playground-2026/workflows/%.0f/assets", copyOut["id"])
	favPath := fmt.Sprintf("/api/v1/playground-2026/assets/%d/favorite", assetAID)
	f.do(t, http.MethodPost, favPath, tokA, nil)

	// Detach own asset.
	wDetach, _ := f.do(t, http.MethodDelete, fmt.Sprintf("/api/v1/playground-2026/workflows/%d/assets/%d", wfID, assetAID), tokA, nil)
	linkedResp, linkedOut := f.do(t, http.MethodGet, copyPath, tokA, nil)
	linked, _ := linkedOut["data"].([]any)
	if linkedResp.Code != http.StatusOK || len(linked) != 1 {
		t.Fatalf("linked assets of copy after detaching original = %d %v", linkedResp.Code, linkedOut)
	}
	first, _ := linked[0].(map[string]any)
	albumIDs, _ := first["album_ids"].([]any)
	if first["id"] != float64(assetAID) || first["is_favorite"] != true || len(albumIDs) != 1 {
		t.Fatalf("missing asset metadata in copy %v", first)
	}
	if wDetach.Code != http.StatusOK {
		t.Fatalf("detach asset = %d", wDetach.Code)
	}

	// 7. Strict cross-tenant isolation: User B gets 404 on every endpoint for User A's workflow.
	if w, _ := f.do(t, http.MethodGet, fmt.Sprintf("/api/v1/playground-2026/workflows/%d", wfID), tokB, nil); w.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant GET expected 404, got %d", w.Code)
	}
	if w, _ := f.do(t, http.MethodPatch, fmt.Sprintf("/api/v1/playground-2026/workflows/%d", wfID), tokB, map[string]any{"name": "hijack"}); w.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant PATCH expected 404, got %d", w.Code)
	}
	if w, _ := f.do(t, http.MethodPost, fmt.Sprintf("/api/v1/playground-2026/workflows/%d/duplicate", wfID), tokB, nil); w.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant duplicate expected 404, got %d", w.Code)
	}
	if w, _ := f.do(t, http.MethodPost, fmt.Sprintf("/api/v1/playground-2026/workflows/%d/assets", wfID), tokB, map[string]any{"asset_ids": []uint64{assetBID}}); w.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant attach expected 404, got %d", w.Code)
	}
	if w, _ := f.do(t, http.MethodDelete, fmt.Sprintf("/api/v1/playground-2026/workflows/%d", wfID), tokB, nil); w.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant DELETE expected 404, got %d", w.Code)
	}

	// 8. Soft delete both workflows & verify 404 afterwards.
	if w, _ := f.do(t, http.MethodDelete, fmt.Sprintf("/api/v1/playground-2026/workflows/%d", wfID), tokA, nil); w.Code != http.StatusOK {
		t.Fatalf("delete wfID = %d", w.Code)
	}
	if w, _ := f.do(t, http.MethodDelete, fmt.Sprintf("/api/v1/playground-2026/workflows/%d", dupID), tokA, nil); w.Code != http.StatusOK {
		t.Fatalf("delete dupID = %d", w.Code)
	}
	if w, _ := f.do(t, http.MethodGet, fmt.Sprintf("/api/v1/playground-2026/workflows/%d", wfID), tokA, nil); w.Code != http.StatusNotFound {
		t.Fatalf("GET after delete expected 404, got %d", w.Code)
	}
}
