// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDiscoverGenericProjectRunners(t *testing.T) {
	emptyDir := t.TempDir()
	if runners := discoverGenericProjectRunners(emptyDir); len(runners) != 0 {
		t.Fatalf("empty project should have 0 runners, got %+v", runners)
	}

	webDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(webDir, "index.html"), []byte("<!doctype html><html><body></body></html>"), 0o644)
	_ = os.WriteFile(filepath.Join(webDir, "app.test.js"), []byte("const assert=require('assert');assert.strictEqual(1,1);"), 0o644)
	webRunners := discoverGenericProjectRunners(webDir)
	ids := map[string]bool{}
	for _, r := range webRunners {
		ids[r.ID] = true
	}
	if !ids["web_preview"] || !ids["verify_web_runtime"] || !ids["node_test"] {
		t.Fatalf("expected web_preview, verify_web_runtime, node_test, got %+v", webRunners)
	}
	if ids["android_build"] {
		t.Fatalf("non-Android web project must never show android_build runner")
	}

	androidDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(androidDir, "AndroidManifest.xml"), []byte("<manifest/>"), 0o644)
	androidRunners := discoverGenericProjectRunners(androidDir)
	foundAndroid := false
	for _, r := range androidRunners {
		if r.ID == "android_build" {
			foundAndroid = true
		}
	}
	if !foundAndroid {
		t.Fatalf("expected android_build runner only when AndroidManifest.xml is present")
	}
}

func TestValidateFileQualityCatchesStubAndBrowserContractDefects(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "index.html"), []byte(`<!doctype html><html><body><canvas id="c"></canvas><script src="app.js"></script></body></html>`), 0o644)

	brokenJS := `
const helper = require('./helper.js');
function update() {
  // Collision detection logic here
  global.ctx.fillRect(0, 0, 10, 10);
}
`
	issues := validateFileQuality(dir, "app.js", brokenJS)
	var msgs []string
	for _, d := range issues {
		msgs = append(msgs, d.Code+": "+d.Message)
	}
	joined := strings.Join(msgs, " | ")
	if !strings.Contains(strings.ToLower(joined), "placeholder") && !strings.Contains(strings.ToLower(joined), "stub") {
		t.Fatalf("expected placeholder/stub defect, got: %s", joined)
	}
	if !strings.Contains(joined, "global") {
		t.Fatalf("expected browser global. defect, got: %s", joined)
	}
	if !strings.Contains(joined, "require") {
		t.Fatalf("expected browser require() defect, got: %s", joined)
	}

	emptyTestJS := `
test('renders frame', () => {
  const ctx = { fillRect() {} };
  ctx.fillRect(0, 0, 10, 10);
});
`
	testIssues := validateFileQuality(dir, "app.test.js", emptyTestJS)
	var testMsgs []string
	for _, d := range testIssues {
		testMsgs = append(testMsgs, d.Code+": "+d.Message)
	}
	if len(testIssues) == 0 || !strings.Contains(strings.ToLower(strings.Join(testMsgs, " ")), "assert") {
		t.Fatalf("expected zero-assertion test defect, got: %+v", testIssues)
	}

	cleanJS := `
function step(x) { return x + 1; }
if (typeof document !== 'undefined') {
  const c = document.getElementById('c');
  if (c && c.getContext) {
    const ctx = c.getContext('2d');
    ctx.fillStyle = '#0f172a';
    ctx.fillRect(0, 0, 100, 100);
  }
}
if (typeof module !== 'undefined' && module.exports) {
  module.exports = { step };
}
`
	cleanIssues := validateFileQuality(dir, "app.js", cleanJS)
	if len(cleanIssues) != 0 {
		t.Fatalf("expected 0 issues for clean dual-safe browser script, got: %+v", cleanIssues)
	}
}

func TestRunGenericProjectRuntimeVerificationRealHeadlessBrowser(t *testing.T) {
	if findHeadlessBrowserBinary() == "" || !commandExistsOnPath("node") {
		t.Skip("headless browser or node not installed in environment")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()

	// 1. Broken web app MUST fail runtime verification
	brokenDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(brokenDir, "index.html"), []byte(`<!doctype html><html><body><canvas id="c" width="320" height="240"></canvas><script src="broken.js"></script></body></html>`), 0o644)
	_ = os.WriteFile(filepath.Join(brokenDir, "broken.js"), []byte(`undefinedRuntimeObject.crashNow();`), 0o644)
	badRep := RunGenericProjectRuntimeVerification(ctx, brokenDir, "index.html")
	if badRep.OK {
		t.Fatalf("broken web app unexpectedly passed runtime verification: %+v", badRep)
	}
	if len(badRep.PageErrors) == 0 {
		t.Fatalf("expected real browser PageErrors for broken web app, got: %+v", badRep)
	}

	// 2. Clean interactive HTML5 Canvas web app MUST pass with non-blank render, input delta, mobile viewport OK, and PNG screenshot
	goodDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(goodDir, "index.html"), []byte(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<style>html,body{margin:0;padding:0;background:#0b1220;color:#fff;overflow-x:hidden}canvas{display:block;max-width:100%;height:auto;margin:0 auto}</style>
</head>
<body>
<canvas id="stage" width="360" height="240"></canvas>
<script src="app.js"></script>
</body>
</html>`), 0o644)
	_ = os.WriteFile(filepath.Join(goodDir, "app.js"), []byte(`
const canvas = document.getElementById('stage');
const ctx = canvas.getContext('2d');
let boxX = 40;
function draw() {
  ctx.fillStyle = '#0f172a';
  ctx.fillRect(0, 0, canvas.width, canvas.height);
  ctx.fillStyle = '#22c55e';
  ctx.fillRect(boxX, 90, 48, 48);
  ctx.fillStyle = '#f59e0b';
  ctx.fillRect(0, 180, canvas.width, 20);
}
window.addEventListener('keydown', (e) => {
  if (e.key === 'ArrowRight') {
    boxX += 40;
    draw();
  }
});
draw();
`), 0o644)

	goodRep := RunGenericProjectRuntimeVerification(ctx, goodDir, "index.html")
	if !goodRep.OK {
		t.Fatalf("clean interactive web app failed verification: %+v", goodRep)
	}
	if goodRep.HTTPStatus != 200 {
		t.Fatalf("expected HTTP 200 in headless browser, got: %+v", goodRep)
	}
	if !goodRep.RenderedNonBlank || goodRep.DistinctColors < 2 {
		t.Fatalf("expected non-blank canvas render, got: %+v", goodRep)
	}
	if !goodRep.InteractiveChanged {
		t.Fatalf("expected interactive state delta after keydown, got: %+v", goodRep)
	}
	if !goodRep.MobileOverflowOK {
		t.Fatalf("expected mobile viewport check to pass, got: %+v", goodRep)
	}
	if !strings.HasPrefix(goodRep.ScreenshotDataURL, "data:image/png;base64,") {
		t.Fatalf("expected base64 PNG screenshot data URL")
	}
}

func TestRemoteCodexWorkspaceEndpointsAndPathContainment(t *testing.T) {
	projectDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(projectDir, "index.html"), []byte("<!doctype html><html><head><title>App</title></head><body><h1>Hello</h1></body></html>"), 0o644)

	cfg := defaultConfig()
	cfg.RootProjectDir = filepath.Dir(projectDir)
	cfg.LastProject = projectDir
	cfg.LastModel = "qwen2.5-coder:14b"
	cfg.EditingEngine = "native"
	appState := NewAppState(cfg, newOfflineTestOllamaClient(t))
	defer appState.Close()

	token, _, err := appState.DirectPairRemoteDevice("Test Phone")
	if err != nil {
		t.Fatal(err)
	}
	remote := NewRemoteServer(appState)

	doReq := func(method, target string, body any, authed bool) *httptest.ResponseRecorder {
		var rBody *bytes.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rBody = bytes.NewReader(b)
		} else {
			rBody = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, "https://127.0.0.1:32146"+target, rBody)
		if authed {
			req.Header.Set("X-LocalCode-Remote-Token", token)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rr := httptest.NewRecorder()
		remote.ServeHTTP(rr, req)
		return rr
	}

	// 1. Project runners
	rr := doReq(http.MethodGet, "/remote/api/project-runners", nil, true)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "web_preview") {
		t.Fatalf("project-runners failed: %d %s", rr.Code, rr.Body.String())
	}

	// 2. Preview ticket + same-origin iframe HTML with injected console bridge
	rr = doReq(http.MethodPost, "/remote/api/preview-ticket", map[string]string{"entry": "index.html"}, true)
	if rr.Code != http.StatusOK {
		t.Fatalf("preview-ticket failed: %d %s", rr.Code, rr.Body.String())
	}
	var ticketResp struct {
		Ticket string `json:"ticket"`
		URL    string `json:"url"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &ticketResp)
	if ticketResp.Ticket == "" || !strings.HasPrefix(ticketResp.URL, "/remote/preview/") {
		t.Fatalf("unexpected preview-ticket response: %+v", ticketResp)
	}

	prevRR := doReq(http.MethodGet, ticketResp.URL, nil, false)
	if prevRR.Code != http.StatusOK {
		t.Fatalf("preview GET failed: %d %s", prevRR.Code, prevRR.Body.String())
	}
	if prevRR.Header().Get("X-Frame-Options") != "SAMEORIGIN" {
		t.Fatalf("expected SAMEORIGIN for preview iframe, got %q", prevRR.Header().Get("X-Frame-Options"))
	}
	if !strings.Contains(prevRR.Body.String(), "lc_preview_log") {
		t.Fatalf("expected injected preview console error bridge")
	}

	// 3. Path traversal MUST be blocked (ServeMux cleans literal .. with 307/404; file-content returns 403 Forbidden)
	escRR := doReq(http.MethodGet, "/remote/preview/"+ticketResp.Ticket+"/../../etc/passwd", nil, false)
	if escRR.Code == http.StatusOK {
		t.Fatalf("expected preview traversal blocked, got 200 OK")
	}
	escFileRR := doReq(http.MethodGet, "/remote/api/file-content?path=../../etc/passwd", nil, true)
	if escFileRR.Code != http.StatusForbidden {
		t.Fatalf("expected file-content traversal 403 Forbidden, got %d", escFileRR.Code)
	}

	// 4. Files list, save, and read back
	saveRR := doReq(http.MethodPost, "/remote/api/file-save", map[string]string{
		"path":    "notes.txt",
		"content": "generic workspace check",
	}, true)
	if saveRR.Code != http.StatusOK {
		t.Fatalf("file-save failed: %d %s", saveRR.Code, saveRR.Body.String())
	}
	readRR := doReq(http.MethodGet, "/remote/api/file-content?path=notes.txt", nil, true)
	if readRR.Code != http.StatusOK || !strings.Contains(readRR.Body.String(), "generic workspace check") {
		t.Fatalf("file-content failed: %d %s", readRR.Code, readRR.Body.String())
	}

	// 5. Ecosystem status
	ecoRR := doReq(http.MethodGet, "/remote/api/ecosystem-status", nil, true)
	if ecoRR.Code != http.StatusOK || !strings.Contains(ecoRR.Body.String(), "qwen2.5-coder:14b") {
		t.Fatalf("ecosystem-status failed: %d %s", ecoRR.Code, ecoRR.Body.String())
	}
}

func TestGenericLiveAgentBlindAcceptance(t *testing.T) {
	if os.Getenv("LOCALCODE_RUN_BLIND_LIVE_TEST") != "1" {
		t.Skip("set LOCALCODE_RUN_BLIND_LIVE_TEST=1 to run a live end-to-end generic agent acceptance test")
	}
	project := strings.TrimSpace(os.Getenv("LOCALCODE_BLIND_PROJECT"))
	prompt := strings.TrimSpace(os.Getenv("LOCALCODE_BLIND_PROMPT"))
	followUp := strings.TrimSpace(os.Getenv("LOCALCODE_BLIND_FOLLOWUP"))
	model := strings.TrimSpace(os.Getenv("LOCALCODE_BLIND_MODEL"))
	if project == "" || prompt == "" {
		t.Fatal("LOCALCODE_BLIND_PROJECT and LOCALCODE_BLIND_PROMPT are required")
	}
	if model == "" {
		model = "qwen2.5-coder:14b"
	}
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOCALCODE_CONFIG_HOME", t.TempDir())
	t.Setenv("LOCALCODE_CACHE_HOME", t.TempDir())

	ctx, cancel := context.WithTimeout(context.Background(), 28*time.Minute)
	defer cancel()

	ollama := NewOllamaClient()
	ollama.BaseURL = "http://127.0.0.1:11434"
	if err := ollama.Discover(ctx); err != nil {
		t.Fatalf("Ollama discovery failed: %v", err)
	}

	cfg := defaultConfig()
	cfg.RootProjectDir = filepath.Dir(project)
	cfg.LastProject = project
	cfg.LastModel = model
	cfg.OllamaDefaultModel = model
	cfg.EditingEngine = editingEngineNative
	cfg.ApprovalMode = "dangerous"
	cfg.SandboxMode = "project"
	cfg.NetworkEnabled = false
	cfg.WebSearchProvider = "disabled"
	cfg.MaxAgentSteps = 45
	cfg.CommandTimeout = 90
	cfg.ModelTimeout = 240
	cfg.AutoStateUpdate = false
	cfg.CreateProjectDocs = false
	state := NewAppState(cfg, ollama)
	defer state.Close()

	th, err := state.NewChat(project)
	if err != nil {
		t.Fatalf("NewChat failed: %v", err)
	}
	runTurn := func(label, msg string) {
		t.Logf("[%s] Starting agent turn on %s with model %s", label, project, model)
		if err := state.StartAgentForThread(msg, model, nil, project, th.ID); err != nil {
			t.Fatalf("[%s] StartAgentForThread failed: %v", label, err)
		}
		deadline := time.Now().Add(14 * time.Minute)
		lastEv := 0
		for {
			state.mu.RLock()
			running := state.Running
			summary := state.LastSummary
			evs := append([]UIEvent(nil), state.Events...)
			state.mu.RUnlock()
			for i := lastEv; i < len(evs); i++ {
				ev := evs[i]
				if ev.Type == "agent_step" || ev.Type == "tool_result" || ev.Type == "final" || ev.Type == "error" || ev.Type == "warning" {
					extra := ""
					if ev.Type == "warning" && strings.TrimSpace(ev.Detail) != "" {
						extra = " | " + truncateText(strings.ReplaceAll(ev.Detail, "\n", " ; "), 280)
					}
					t.Logf("[%s %s] %s (%s %s): %s%s", label, time.Now().Format("15:04:05"), ev.Type, ev.Action, ev.Path, truncateText(ev.Message, 200), extra)
				}
			}
			lastEv = len(evs)
			if !running {
				t.Logf("[%s] Finished. Summary: %s", label, truncateText(summary, 300))
				break
			}
			if time.Now().After(deadline) {
				state.StopAgent()
				t.Fatalf("[%s] timed out waiting for agent turn", label)
			}
			time.Sleep(2 * time.Second)
		}
	}

	runTurn("turn1", prompt)
	if followUp != "" {
		runTurn("turn2", followUp)
	}

	// Verify runtime via W4 generic verifier
	vctx, vcancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer vcancel()
	rep := RunGenericProjectRuntimeVerification(vctx, project, "")
	rawRep, _ := json.MarshalIndent(rep, "", "  ")
	_ = os.MkdirAll(filepath.Join(project, ".localcode"), 0o755)
	_ = os.WriteFile(filepath.Join(project, ".localcode", "blind_verification_report.json"), rawRep, 0o644)
	t.Logf("RUNTIME VERIFICATION REPORT: ok=%v type=%s http=%d non_blank=%v colors=%d interactive=%v mobile=%v defects=%d page_errs=%d console_errs=%d tests=%v/%v summary=%s",
		rep.OK, rep.ProjectType, rep.HTTPStatus, rep.RenderedNonBlank, rep.DistinctColors, rep.InteractiveChanged, rep.MobileOverflowOK,
		len(rep.CodeDefects), len(rep.PageErrors), len(rep.ConsoleErrors), rep.TestsRan, rep.TestsPassed, rep.Summary)
	if !rep.OK {
		t.Fatalf("Blind acceptance runtime verification FAILED: %s", string(rawRep))
	}

	// Verify mobile remote preview endpoint serves the created app cleanly
	token, _, err := state.DirectPairRemoteDevice("Blind Test Phone")
	if err != nil {
		t.Fatal(err)
	}
	remote := NewRemoteServer(state)
	ticketBody, _ := json.Marshal(map[string]string{"project": project, "entry": rep.Entry})
	tReq := httptest.NewRequest(http.MethodPost, "https://127.0.0.1:32146/remote/api/preview-ticket", bytes.NewReader(ticketBody))
	tReq.Header.Set("X-LocalCode-Remote-Token", token)
	tReq.Header.Set("Content-Type", "application/json")
	tRR := httptest.NewRecorder()
	remote.ServeHTTP(tRR, tReq)
	if tRR.Code != http.StatusOK {
		t.Fatalf("preview-ticket failed: %d %s", tRR.Code, tRR.Body.String())
	}
	var tk struct {
		URL string `json:"url"`
	}
	_ = json.Unmarshal(tRR.Body.Bytes(), &tk)
	pReq := httptest.NewRequest(http.MethodGet, "https://127.0.0.1:32146"+tk.URL, nil)
	pRR := httptest.NewRecorder()
	remote.ServeHTTP(pRR, pReq)
	if pRR.Code != http.StatusOK || !strings.Contains(pRR.Body.String(), "lc_preview_log") {
		t.Fatalf("mobile preview serving failed: %d", pRR.Code)
	}
	t.Logf("MOBILE PREVIEW VERIFIED: %s (HTTP %d, %d bytes)", tk.URL, pRR.Code, pRR.Body.Len())
}
