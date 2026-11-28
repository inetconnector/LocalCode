package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCommandEngineUpstreamRejectsNonLoopback(t *testing.T) {
	t.Setenv("NOMAMICA_COMMAND_ENGINE_URL", "https://api.paid-external.example.com")
	if _, err := CommandEngineUpstreamURL(); err == nil {
		t.Fatalf("expected non-loopback upstream URL to be rejected fail-closed")
	}
}

func TestCommandEngineProxyForwardsLoopbackAndTagsLocalCodeOrigin(t *testing.T) {
	var seenOrigin string
	var seenProfile string
	var seenTenant string

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenTenant = r.Header.Get("X-NomaMica-Tenant")
		if r.Method == http.MethodPost {
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode failed: %v", err)
			}
			seenOrigin, _ = body["origin"].(string)
			seenProfile, _ = body["runtime_profile"].(string)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":      "SUCCESS",
			"cost_policy": map[string]any{"actual_external_cost": 0},
		})
	}))
	defer upstream.Close()

	t.Setenv("NOMAMICA_COMMAND_ENGINE_URL", upstream.URL)
	srv := &Server{}
	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/commands/execute",
		bytes.NewBufferString(`{"text":"/DEV-MODE + /SECURITY-AUDIT + /TEST-MODE + /CHECKLIST\nAudit local handler"}`),
	)
	req.Header.Set("X-NomaMica-Tenant", "tenant-lc")
	rec := httptest.NewRecorder()
	srv.handleCommandEngineProxy(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}
	if seenOrigin != "LOCALCODE_WORKFLOW" {
		t.Fatalf("expected origin=LOCALCODE_WORKFLOW, got %q", seenOrigin)
	}
	if seenProfile != "localcode" {
		t.Fatalf("expected runtime_profile=localcode, got %q", seenProfile)
	}
	if seenTenant != "tenant-lc" {
		t.Fatalf("expected tenant header forwarded, got %q", seenTenant)
	}
}

func TestCommandEngineProxyFailsClosedWhenUnavailable(t *testing.T) {
	t.Setenv("NOMAMICA_COMMAND_ENGINE_URL", "http://127.0.0.1:1")
	srv := &Server{}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/commands", nil)
	rec := httptest.NewRecorder()
	srv.handleCommandEngineProxy(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 fail-closed when upstream down, got %d", rec.Code)
	}
}
