package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const (
	defaultCommandEngineUpstream = "http://127.0.0.1:8000"
	maxCommandProxyBodyBytes     = 65536
)

// CommandEngineUpstreamURL resolves the configured loopback Command Engine URL.
// Fail-closed: rejects any non-loopback host to prevent SSRF or paid external routing.
func CommandEngineUpstreamURL() (string, error) {
	raw := strings.TrimSpace(os.Getenv("NOMAMICA_COMMAND_ENGINE_URL"))
	if raw == "" {
		raw = defaultCommandEngineUpstream
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", errors.New("INVALID_COMMAND_ENGINE_URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", errors.New("UNSUPPORTED_COMMAND_ENGINE_SCHEME")
	}
	if !loopbackRequestHost(u.Host) {
		return "", errors.New("NON_LOOPBACK_COMMAND_ENGINE_BLOCKED")
	}
	return strings.TrimRight(raw, "/"), nil
}

func writeCommandJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// handleCommandEngineProxy exposes /api/v1/commands and /api/v1/commands/*
// inside LocalCode by forwarding strictly over loopback to the canonical
// NomaMica Command Engine (single source of truth; zero shell bypass; zero external cost).
func (s *Server) handleCommandEngineProxy(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		writeCommandJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "METHOD_NOT_ALLOWED"})
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/api/v1/commands") {
		writeCommandJSON(w, http.StatusNotFound, map[string]any{"error": "NOT_FOUND"})
		return
	}

	upstreamBase, err := CommandEngineUpstreamURL()
	if err != nil {
		writeCommandJSON(w, http.StatusForbidden, map[string]any{
			"error":   err.Error(),
			"message": "Command Engine upstream must be a verified loopback endpoint (fail-closed).",
		})
		return
	}

	var bodyBytes []byte
	if r.Method == http.MethodPost {
		limited := io.LimitReader(r.Body, maxCommandProxyBodyBytes+1)
		bodyBytes, err = io.ReadAll(limited)
		if err != nil {
			writeCommandJSON(w, http.StatusBadRequest, map[string]any{"error": "INVALID_BODY"})
			return
		}
		if len(bodyBytes) > maxCommandProxyBodyBytes {
			writeCommandJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"error": "PAYLOAD_TOO_LARGE"})
			return
		}
		// Ensure LocalCode origin and localcode runtime profile are explicitly tagged when missing
		if len(bytes.TrimSpace(bodyBytes)) > 0 {
			var parsed map[string]any
			if jsonErr := json.Unmarshal(bodyBytes, &parsed); jsonErr == nil && parsed != nil {
				if _, ok := parsed["origin"]; !ok {
					parsed["origin"] = "LOCALCODE_WORKFLOW"
				}
				if _, ok := parsed["runtime_profile"]; !ok {
					parsed["runtime_profile"] = "localcode"
				}
				if encoded, mErr := json.Marshal(parsed); mErr == nil {
					bodyBytes = encoded
				}
			}
		}
	}

	targetURL := upstreamBase + r.URL.Path
	if r.URL.RawQuery != "" {
		targetURL += "?" + r.URL.RawQuery
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	var bodyReader io.Reader
	if len(bodyBytes) > 0 {
		bodyReader = bytes.NewReader(bodyBytes)
	}
	req, err := http.NewRequestWithContext(ctx, r.Method, targetURL, bodyReader)
	if err != nil {
		writeCommandJSON(w, http.StatusBadGateway, map[string]any{"error": "COMMAND_ENGINE_REQUEST_FAILED"})
		return
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	if tenant := strings.TrimSpace(r.Header.Get("X-NomaMica-Tenant")); tenant != "" {
		req.Header.Set("X-NomaMica-Tenant", tenant)
	}
	if idem := strings.TrimSpace(r.Header.Get("Idempotency-Key")); idem != "" {
		req.Header.Set("Idempotency-Key", idem)
	}
	if nonce := strings.TrimSpace(r.Header.Get("X-Request-Nonce")); nonce != "" {
		req.Header.Set("X-Request-Nonce", nonce)
	}
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); auth != "" {
		req.Header.Set("Authorization", auth)
	}
	if tok := strings.TrimSpace(r.Header.Get("X-AgentOS-Token")); tok != "" {
		req.Header.Set("X-AgentOS-Token", tok)
	} else if envTok := strings.TrimSpace(os.Getenv("AGENTOS_API_SECRET")); envTok != "" {
		req.Header.Set("X-AgentOS-Token", envTok)
	}
	if apiKey := strings.TrimSpace(r.Header.Get("X-API-Key")); apiKey != "" {
		req.Header.Set("X-API-Key", apiKey)
	}

	client := &http.Client{
		Timeout: 15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		writeCommandJSON(w, http.StatusServiceUnavailable, map[string]any{
			"error":         "COMMAND_ENGINE_UNAVAILABLE",
			"external_cost": 0,
			"fail_closed":   true,
		})
		return
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		writeCommandJSON(w, http.StatusBadGateway, map[string]any{"error": "COMMAND_ENGINE_READ_FAILED"})
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(respBody)
}
