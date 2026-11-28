package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type failingBodyReader struct{}

func (failingBodyReader) Read([]byte) (int, error) { return 0, errors.New("read failed") }
func (failingBodyReader) Close() error             { return nil }

func TestCommandEngineUpstreamURLValidation(t *testing.T) {
	// Default loopback fallback when env unset
	t.Setenv("NOMAMICA_COMMAND_ENGINE_URL", "")
	got, err := CommandEngineUpstreamURL()
	if err != nil || got != defaultCommandEngineUpstream {
		t.Fatalf("expected default upstream %q, got %q err=%v", defaultCommandEngineUpstream, got, err)
	}

	// Non-loopback rejected
	t.Setenv("NOMAMICA_COMMAND_ENGINE_URL", "https://api.paid-external.example.com")
	if _, err := CommandEngineUpstreamURL(); err == nil {
		t.Fatalf("expected non-loopback upstream URL to be rejected fail-closed")
	}

	// Unsupported scheme rejected
	t.Setenv("NOMAMICA_COMMAND_ENGINE_URL", "ftp://127.0.0.1:8000")
	if _, err := CommandEngineUpstreamURL(); err == nil {
		t.Fatalf("expected unsupported scheme to be rejected")
	}

	// Invalid URL syntax rejected
	t.Setenv("NOMAMICA_COMMAND_ENGINE_URL", "http://[::1]:badport")
	if _, err := CommandEngineUpstreamURL(); err == nil {
		t.Fatalf("expected malformed URL to be rejected")
	}
}

func TestCommandEngineProxyMethodPathBodyAndHeaderGuards(t *testing.T) {
	srv := &Server{}

	// 405 on DELETE
	req405 := httptest.NewRequest(http.MethodDelete, "/api/v1/commands", nil)
	rec405 := httptest.NewRecorder()
	srv.handleCommandEngineProxy(rec405, req405)
	if rec405.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", rec405.Code)
	}

	// 404 on unexpected prefix
	req404 := httptest.NewRequest(http.MethodGet, "/api/v1/other", nil)
	rec404 := httptest.NewRecorder()
	srv.handleCommandEngineProxy(rec404, req404)
	if rec404.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", rec404.Code)
	}

	// 403 on non-loopback upstream
	t.Setenv("NOMAMICA_COMMAND_ENGINE_URL", "https://evil.example.org")
	req403 := httptest.NewRequest(http.MethodGet, "/api/v1/commands", nil)
	rec403 := httptest.NewRecorder()
	srv.handleCommandEngineProxy(rec403, req403)
	if rec403.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d", rec403.Code)
	}

	// 400 on body read error
	t.Setenv("NOMAMICA_COMMAND_ENGINE_URL", "http://127.0.0.1:8000")
	req400 := httptest.NewRequest(http.MethodPost, "/api/v1/commands/execute", nil)
	req400.Body = failingBodyReader{}
	rec400 := httptest.NewRecorder()
	srv.handleCommandEngineProxy(rec400, req400)
	if rec400.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on body read error, got %d", rec400.Code)
	}

	// 413 on oversized body (> 64 KiB)
	huge := strings.Repeat("A", maxCommandProxyBodyBytes+10)
	req413 := httptest.NewRequest(http.MethodPost, "/api/v1/commands/execute", strings.NewReader(huge))
	rec413 := httptest.NewRecorder()
	srv.handleCommandEngineProxy(rec413, req413)
	if rec413.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 on oversized body, got %d", rec413.Code)
	}
}

func TestCommandEngineProxyForwardsLoopbackAndTagsLocalCodeOrigin(t *testing.T) {
	var seenOrigin string
	var seenProfile string
	var seenTenant string
	var seenIdem string
	var seenNonce string
	var seenAuth string
	var seenQuery string

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenTenant = r.Header.Get("X-NomaMica-Tenant")
		seenIdem = r.Header.Get("Idempotency-Key")
		seenNonce = r.Header.Get("X-Request-Nonce")
		seenAuth = r.Header.Get("Authorization")
		seenQuery = r.URL.RawQuery
		if r.URL.Path == "/api/v1/commands/redirect" {
			http.Redirect(w, r, "https://external.example.com", http.StatusFound)
			return
		}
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
		"/api/v1/commands/execute?lang=de",
		bytes.NewBufferString(`{"text":"/DEV-MODE + /SECURITY-AUDIT + /TEST-MODE + /CHECKLIST\nAudit local handler"}`),
	)
	req.Header.Set("X-NomaMica-Tenant", "tenant-lc")
	req.Header.Set("Idempotency-Key", "idem-lc-1")
	req.Header.Set("X-Request-Nonce", "nonce-lc-0001")
	req.Header.Set("Authorization", "Bearer test-token")
	rec := httptest.NewRecorder()
	srv.handleCommandEngineProxy(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}
	if seenOrigin != "LOCALCODE_WORKFLOW" || seenProfile != "localcode" {
		t.Fatalf("unexpected origin/profile: %q / %q", seenOrigin, seenProfile)
	}
	if seenTenant != "tenant-lc" || seenIdem != "idem-lc-1" || seenNonce != "nonce-lc-0001" || seenAuth != "Bearer test-token" || seenQuery != "lang=de" {
		t.Fatalf("expected headers and query forwarded cleanly")
	}

	// Verify redirects are NOT followed (returns 302 directly)
	reqRedir := httptest.NewRequest(http.MethodGet, "/api/v1/commands/redirect", nil)
	recRedir := httptest.NewRecorder()
	srv.handleCommandEngineProxy(recRedir, reqRedir)
	if recRedir.Code != http.StatusFound {
		t.Fatalf("expected redirect not followed (302), got %d", recRedir.Code)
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
