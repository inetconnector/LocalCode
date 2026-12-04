// SPDX-License-Identifier: Apache-2.0

package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCoverageBoost_FrontierHarnessPlanAndRepoMap(t *testing.T) {
	proj := t.TempDir()
	_ = os.WriteFile(filepath.Join(proj, "app.js"), []byte("export function bootApp() {}\nclass Engine {}\nconst render = () => {};\n"), 0o644)
	_ = os.WriteFile(filepath.Join(proj, "helper.py"), []byte("def compute_score():\n    return 1\nclass Runner:\n    pass\n"), 0o644)
	_ = os.WriteFile(filepath.Join(proj, "main.go"), []byte("package main\nfunc main() {}\nfunc (s *Srv) Handle() {}\n"), 0o644)
	_ = os.WriteFile(filepath.Join(proj, "index.html"), []byte("<!doctype html><html><body><script src=\"app.js\"></script></body></html>"), 0o644)
	_ = os.WriteFile(filepath.Join(proj, "package.json"), []byte(`{"devDependencies":{"vite":"^5.0.0"}}`), 0o644)

	if !workspaceHasBundler(proj) {
		t.Fatalf("expected workspaceHasBundler=true for vite package.json")
	}
	targets := collectHTMLScriptTargets(proj)
	if !targets["app.js"] {
		t.Fatalf("expected app.js in collectHTMLScriptTargets, got %#v", targets)
	}

	plan := WorkspacePlan{
		TaskSummary:   "Build feature",
		RuntimeTarget: "browser_web",
		EntryPoint:    "index.html",
		Steps: []WorkspacePlanStep{
			{ID: "app.js", Title: "app.js bootstrap", Status: "pending", Notes: "entry"},
			{ID: "tests", Title: "tests", Status: "pending"},
		},
		OpenDefects: []string{"none"},
	}
	if err := saveWorkspacePlan(proj, plan); err != nil {
		t.Fatalf("saveWorkspacePlan failed: %v", err)
	}
	markWorkspacePlanStepForPath(proj, "app.js", "done")
	loaded := loadWorkspacePlan(proj)
	if loaded == nil || loaded.Steps[0].Status != "done" {
		t.Fatalf("expected step app.js marked done, got %#v", loaded)
	}
	repoMap := buildLiveWorkspaceRepoMap(proj)
	for _, want := range []string{"app.js", "bootApp", "compute_score", "Handle", "ACTIVE WORKSPACE PLAN"} {
		if !strings.Contains(repoMap, want) {
			t.Fatalf("repoMap missing %q:\n%s", want, repoMap)
		}
	}
	if syms := extractFileSymbols(".html", `<script src="bundle.js"></script>`); len(syms) == 0 {
		t.Fatalf("expected HTML script symbol")
	}
}

func TestCoverageBoost_RemoteCodexWorkspaceHandlers(t *testing.T) {
	root := t.TempDir()
	proj := filepath.Join(root, "demo")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(proj, "hello.txt"), []byte("hello world"), 0o644)

	cfg := defaultConfig()
	cfg.RootProjectDir = root
	state := NewAppState(cfg, NewOllamaClient())
	state.Project = proj
	rs := NewRemoteServer(state)

	// 1. Files list (GET + method not allowed)
	rrMethod := httptest.NewRecorder()
	rs.handleRemoteFilesList(rrMethod, httptest.NewRequest(http.MethodPost, "/remote/api/files/list", nil))
	if rrMethod.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", rrMethod.Code)
	}
	rrList := httptest.NewRecorder()
	rs.handleRemoteFilesList(rrList, httptest.NewRequest(http.MethodGet, "/remote/api/files/list?project="+proj, nil))
	if rrList.Code != http.StatusOK || !strings.Contains(rrList.Body.String(), "hello.txt") {
		t.Fatalf("handleRemoteFilesList failed: %d %s", rrList.Code, rrList.Body.String())
	}

	// 2. File content & save
	rrContent := httptest.NewRecorder()
	rs.handleRemoteFileContent(rrContent, httptest.NewRequest(http.MethodGet, "/remote/api/files/content?project="+proj+"&path=hello.txt", nil))
	if rrContent.Code != http.StatusOK || !strings.Contains(rrContent.Body.String(), "hello world") {
		t.Fatalf("handleRemoteFileContent failed: %d %s", rrContent.Code, rrContent.Body.String())
	}
	saveBody, _ := json.Marshal(map[string]string{"project": proj, "path": "notes.md", "content": "# Saved\n"})
	rrSave := httptest.NewRecorder()
	rs.handleRemoteFileSave(rrSave, httptest.NewRequest(http.MethodPost, "/remote/api/files/save", bytes.NewReader(saveBody)))
	if rrSave.Code != http.StatusOK {
		t.Fatalf("handleRemoteFileSave failed: %d %s", rrSave.Code, rrSave.Body.String())
	}

	// 3. Workspace plan + ecosystem status
	rrPlan := httptest.NewRecorder()
	rs.handleRemoteWorkspacePlan(rrPlan, httptest.NewRequest(http.MethodGet, "/remote/api/workspace/plan?project="+proj, nil))
	if rrPlan.Code != http.StatusOK || !strings.Contains(rrPlan.Body.String(), "repo_map") {
		t.Fatalf("handleRemoteWorkspacePlan failed: %d %s", rrPlan.Code, rrPlan.Body.String())
	}
	rrEco := httptest.NewRecorder()
	rs.handleRemoteEcosystemStatus(rrEco, httptest.NewRequest(http.MethodGet, "/remote/api/ecosystem", nil))
	if rrEco.Code != http.StatusOK || !strings.Contains(rrEco.Body.String(), "mcp_servers") {
		t.Fatalf("handleRemoteEcosystemStatus failed: %d %s", rrEco.Code, rrEco.Body.String())
	}

	// 4. Git summary & actions (init, unsupported, missing commit msg)
	rrGitSum := httptest.NewRecorder()
	rs.handleRemoteGitSummary(rrGitSum, httptest.NewRequest(http.MethodGet, "/remote/api/git/summary?project="+proj, nil))
	if rrGitSum.Code != http.StatusOK {
		t.Fatalf("handleRemoteGitSummary failed: %d", rrGitSum.Code)
	}
	initBody, _ := json.Marshal(map[string]string{"project": proj, "action": "init"})
	rrGitInit := httptest.NewRecorder()
	rs.handleRemoteGitAction(rrGitInit, httptest.NewRequest(http.MethodPost, "/remote/api/git/action", bytes.NewReader(initBody)))
	if rrGitInit.Code != http.StatusOK {
		t.Fatalf("handleRemoteGitAction init failed: %d %s", rrGitInit.Code, rrGitInit.Body.String())
	}
	badGitBody, _ := json.Marshal(map[string]string{"project": proj, "action": "invalid_op"})
	rrGitBad := httptest.NewRecorder()
	rs.handleRemoteGitAction(rrGitBad, httptest.NewRequest(http.MethodPost, "/remote/api/git/action", bytes.NewReader(badGitBody)))
	if rrGitBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid git action, got %d", rrGitBad.Code)
	}
	emptyMsgBody, _ := json.Marshal(map[string]string{"project": proj, "action": "commit", "message": ""})
	rrGitEmpty := httptest.NewRecorder()
	rs.handleRemoteGitAction(rrGitEmpty, httptest.NewRequest(http.MethodPost, "/remote/api/git/action", bytes.NewReader(emptyMsgBody)))
	if rrGitEmpty.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on empty commit msg, got %d", rrGitEmpty.Code)
	}

	// 5. Remote PTY list & invalid action + VerifyRuntime
	ptyListBody, _ := json.Marshal(map[string]string{"project": proj, "action": "list"})
	rrPty := httptest.NewRecorder()
	rs.handleRemotePTY(rrPty, httptest.NewRequest(http.MethodPost, "/remote/api/pty", bytes.NewReader(ptyListBody)))
	if rrPty.Code != http.StatusOK {
		t.Fatalf("handleRemotePTY list failed: %d %s", rrPty.Code, rrPty.Body.String())
	}
	ptyBadBody, _ := json.Marshal(map[string]string{"project": proj, "action": "unknown"})
	rrPtyBad := httptest.NewRecorder()
	rs.handleRemotePTY(rrPtyBad, httptest.NewRequest(http.MethodPost, "/remote/api/pty", bytes.NewReader(ptyBadBody)))
	if rrPtyBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid pty action, got %d", rrPtyBad.Code)
	}
	verBody, _ := json.Marshal(map[string]string{"project": proj})
	rrVer := httptest.NewRecorder()
	rs.handleRemoteVerifyRuntime(rrVer, httptest.NewRequest(http.MethodPost, "/remote/api/verify/runtime", bytes.NewReader(verBody)))
	if rrVer.Code != http.StatusOK {
		t.Fatalf("handleRemoteVerifyRuntime failed: %d %s", rrVer.Code, rrVer.Body.String())
	}
}

func TestCoverageBoost_BatchExecProgressAndAuthMirroring(t *testing.T) {
	proj := t.TempDir()
	_ = os.WriteFile(filepath.Join(proj, "a.txt"), []byte("alpha"), 0o644)
	_ = os.WriteFile(filepath.Join(proj, "b.txt"), []byte("beta"), 0o644)

	cfg := defaultConfig()
	cfg.RootProjectDir = filepath.Dir(proj)
	state := NewAppState(cfg, NewOllamaClient())
	state.Project = proj

	// ExecuteToolActionBatch parallel READ_ONLY batch
	results := state.ExecuteToolActionBatch(context.Background(), proj, []AgentAction{
		{Action: "read_file", Path: "a.txt"},
		{Action: "read_file", Path: "b.txt"},
	})
	if len(results) != 2 || !results[0].Parallel || !results[1].Parallel {
		t.Fatalf("expected 2 parallel read results, got %#v", results)
	}

	// syncRunProgressBlueprint + mirrorProgressToSuite + syncSwarmRosterToAgentOS with X-AgentOS-Token
	var tokMu sync.Mutex
	var gotAgentToken string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if tok := r.Header.Get("X-AgentOS-Token"); tok != "" {
			tokMu.Lock()
			gotAgentToken = tok
			tokMu.Unlock()
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	t.Setenv("AGENTOS_URL", srv.URL)
	t.Setenv("NOMA_BRIDGE_URL", srv.URL)
	t.Setenv("AGENTOS_API_SECRET", "unit-secret-token-42")

	state.syncRunProgressBlueprint(&nomaArchitecturePlan{
		Summary: "Build app",
		Modules: []nomaPlannedModule{
			{Path: "core.js", Role: "core"},
			{Path: "ui.js", Role: "ui"},
		},
	}, "Build app", taskIntent{}, cfg)

	mirrorProgressToSuite(&RunProgressState{RunID: "run-1", Active: true, Focus: "testing"})
	syncSwarmRosterToAgentOS(proj, 1, []SwarmSubagentEntry{{ID: "ag-1", Status: "running"}})
	tokMu.Lock()
	capturedToken := gotAgentToken
	tokMu.Unlock()
	if capturedToken != "unit-secret-token-42" {
		t.Fatalf("expected X-AgentOS-Token propagation, got %q", capturedToken)
	}
	if activeParallelReadWorkers() < 0 {
		t.Fatalf("expected non-negative activeParallelReadWorkers")
	}

	// Cover LoadLocalCodeRepoMemory + Save roundtrip + SafetyFingerprint
	mem, err := LoadLocalCodeRepoMemory(proj)
	if err != nil {
		t.Fatalf("LoadLocalCodeRepoMemory failed: %v", err)
	}
	mem.Symbols["s1"] = RepoSymbolEntry{SymbolID: "s1", FilePath: "a.txt", Name: "alpha", Kind: "var"}
	if err := mem.Save(proj); err != nil {
		t.Fatalf("LocalCodeRepoMemory.Save failed: %v", err)
	}
	reloaded, err := LoadLocalCodeRepoMemory(proj)
	if err != nil || reloaded.Symbols["s1"].Name != "alpha" {
		t.Fatalf("reloaded repo memory mismatch: err=%v mem=%#v", err, reloaded)
	}
}

func TestCoverageBoost_RepoMemoryBrowserOllamaAndVerifier(t *testing.T) {
	proj := t.TempDir()
	cfg := defaultConfig()
	cfg.NetworkEnabled = false

	// 1. LocalCodeRepoMemory full TMS lifecycle & DE/EN prompt formatting
	mem, err := LoadLocalCodeRepoMemory(proj)
	if err != nil {
		t.Fatal(err)
	}
	if ctxEmpty := mem.FormatPromptContext("de"); ctxEmpty != "" {
		t.Fatalf("expected empty prompt context for empty memory, got %q", ctxEmpty)
	}
	mem.BindCommentOrDoc("sym_auth", "test", "auth_test.go", "hash_v1", "func Auth()")
	drifted := mem.UpsertSymbolAndPropagateTMS(RepoSymbolEntry{
		SymbolID: "sym_auth", FilePath: "auth.go", Name: "Auth", Kind: "function",
		Signature: "func Auth(ctx context.Context)", BodyHash: "hash_v2", Language: "go",
	})
	if len(drifted) != 1 || drifted[0].Status != "STALE" {
		t.Fatalf("expected 1 STALE TMS drift, got %#v", drifted)
	}
	mem.LearnInvariantFromCorrection("eval(", "Never call eval()", "Niemals eval() aufrufen")
	if hits := mem.CheckInvariants("x = eval(userInput)"); len(hits) != 1 {
		t.Fatalf("expected 1 invariant violation, got %d", len(hits))
	}
	deCtx := mem.FormatPromptContext("de")
	enCtx := mem.FormatPromptContext("en")
	if !strings.Contains(deCtx, "INVARIANT") || !strings.Contains(deCtx, "STALE") || !strings.Contains(enCtx, "NOMA REPO CODE MEMORY") {
		t.Fatalf("unexpected prompt contexts:\nDE=%s\nEN=%s", deCtx, enCtx)
	}
	// Restore matching hash -> STALE clears back to ACTIVE
	mem.UpsertSymbolAndPropagateTMS(RepoSymbolEntry{
		SymbolID: "sym_auth", FilePath: "auth.go", Name: "Auth", Kind: "function",
		Signature: "func Auth()", BodyHash: "hash_v1", Language: "go",
	})

	// 2. Browser automation error/fallback paths + HTML parsing
	ctx := context.Background()
	if _, err := BrowserNavigate(ctx, cfg, proj, "not-a-valid-url"); err == nil {
		t.Fatalf("expected error on invalid URL")
	}
	if _, err := BrowserNavigate(ctx, cfg, proj, "http://127.0.0.1:1"); err == nil {
		t.Fatalf("expected error navigating to blocked/offline URL")
	}
	if out, err := BrowserInspect(ctx, cfg, proj, "button"); err != nil || !strings.Contains(out, "BROWSER INSPECT") {
		t.Fatalf("unexpected BrowserInspect result: %q err=%v", out, err)
	}
	if _, err := BrowserClick(ctx, cfg, proj, ""); err == nil {
		t.Fatalf("expected error on empty click selector")
	}
	if _, err := BrowserClick(ctx, cfg, proj, "#submit"); err == nil {
		t.Fatalf("expected error when Playwright MCP disabled")
	}
	if _, err := BrowserType(ctx, cfg, proj, "", "hi"); err == nil {
		t.Fatalf("expected error on empty type selector")
	}
	if _, err := BrowserType(ctx, cfg, proj, "#q", "hi"); err == nil {
		t.Fatalf("expected error when Playwright MCP disabled")
	}
	if _, err := BrowserExtract(ctx, cfg, proj, "not-a-url", "p"); err == nil {
		t.Fatalf("expected error on invalid extract URL")
	}
	if _, err := BrowserExtract(ctx, cfg, proj, "http://127.0.0.1:1", "p"); err == nil {
		t.Fatalf("expected error extracting blocked URL")
	}
	sum := parseHTMLToSummary("https://example.com", `<html><head><title>Demo Page</title></head><body><h1>Hi</h1><input id="q" name="query"><button>Go</button><a href="/docs">Docs</a></body></html>`, 200)
	if sum.Title != "Demo Page" {
		t.Fatalf("unexpected parseHTMLToSummary: %#v", sum)
	}

	// 3. OllamaClient.Tags via httptest
	tagSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/tags" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"models":[{"name":"qwen3:14b","size":9000000000,"modified_at":"2026-12-04T12:00:00Z"}]}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer tagSrv.Close()
	oc := NewOllamaClient()
	oc.BaseURL = tagSrv.URL
	models, err := oc.Tags(ctx)
	if err != nil || len(models) != 1 || models[0].Name != "qwen3:14b" {
		t.Fatalf("unexpected OllamaClient.Tags result: %#v err=%v", models, err)
	}
	ocErr := NewOllamaClient()
	ocErr.BaseURL = tagSrv.URL + "/bad"
	if _, err := ocErr.Tags(ctx); err == nil {
		t.Fatalf("expected error on 404 tags endpoint")
	}

	// 4. runProjectTestsForVerification (Node + Go temp repos)
	nodeProj := t.TempDir()
	_ = os.WriteFile(filepath.Join(nodeProj, "sample.test.mjs"), []byte("import test from 'node:test'; import assert from 'node:assert/strict'; test('ok', () => assert.equal(1+1, 2));\n"), 0o644)
	repNode := &RuntimeVerificationReport{}
	runProjectTestsForVerification(ctx, nodeProj, repNode)
	if !repNode.TestsRan || !repNode.TestsPassed {
		t.Fatalf("expected node test pass, got %#v", repNode)
	}

	goProj := t.TempDir()
	_ = os.WriteFile(filepath.Join(goProj, "go.mod"), []byte("module tiny\ngo 1.21\n"), 0o644)
	_ = os.WriteFile(filepath.Join(goProj, "tiny_test.go"), []byte("package tiny\nimport \"testing\"\nfunc TestOk(t *testing.T) {}\n"), 0o644)
	repGo := &RuntimeVerificationReport{}
	runProjectTestsForVerification(ctx, goProj, repGo)
	if !repGo.TestsRan || !repGo.TestsPassed {
		t.Fatalf("expected go test pass, got %#v", repGo)
	}

	// 5. runLSPAction validation branches + misc helpers
	if _, err := runLSPAction(ctx, proj, cfg, AgentAction{}); err == nil {
		t.Fatalf("expected error on empty LSP path")
	}
	subDir := filepath.Join(proj, "sub")
	_ = os.MkdirAll(subDir, 0o755)
	if _, err := runLSPAction(ctx, proj, cfg, AgentAction{Path: "sub"}); err == nil {
		t.Fatalf("expected error on LSP directory path")
	}
	_ = os.WriteFile(filepath.Join(proj, "bin.dat"), []byte{0, 1, 2, 3, 255, 0}, 0o644)
	if _, err := runLSPAction(ctx, proj, cfg, AgentAction{Path: "bin.dat"}); err == nil {
		t.Fatalf("expected error on binary LSP file")
	}
	_ = os.WriteFile(filepath.Join(proj, "plain.unknownext"), []byte("hello"), 0o644)
	if _, err := runLSPAction(ctx, proj, cfg, AgentAction{Path: "plain.unknownext"}); err == nil {
		t.Fatalf("expected error on unsupported LSP extension")
	}
	_ = powershellExecutable(proj, cfg)
}

func TestCoverageBoost_CIUncoveredCorePaths(t *testing.T) {
	ctx := context.Background()
	proj := t.TempDir()
	cfg := defaultConfig()
	cfg.RootProjectDir = filepath.Dir(proj)

	// 1. fetchOntologicalPromptBrief: non-loopback rejected, 500 ignored, invalid JSON ignored, 200 formatted
	t.Setenv("NOMA_BRIDGE_URL", "https://example.com:9090")
	if got := fetchOntologicalPromptBrief(ctx, "fix auth", proj); got != "" {
		t.Fatalf("expected empty brief for non-loopback URL, got %q", got)
	}
	var briefMode string
	briefSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch briefMode {
		case "500":
			w.WriteHeader(http.StatusInternalServerError)
		case "badjson":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("{not-json"))
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"refined":{"language":"de","task_mode":"code_edit","cross_lingual_en_terms":["authentication","token"],"extracted_constraints":["fail-closed","de/en"]}}`))
		}
	}))
	defer briefSrv.Close()
	t.Setenv("NOMA_BRIDGE_URL", briefSrv.URL)
	briefMode = "500"
	if got := fetchOntologicalPromptBrief(ctx, "fix auth", proj); got != "" {
		t.Fatalf("expected empty brief on 500, got %q", got)
	}
	briefMode = "badjson"
	if got := fetchOntologicalPromptBrief(ctx, "fix auth", proj); got != "" {
		t.Fatalf("expected empty brief on bad JSON, got %q", got)
	}
	briefMode = "ok"
	if got := fetchOntologicalPromptBrief(ctx, "fix auth", proj); !strings.Contains(got, "authentication") || !strings.Contains(got, "fail-closed") {
		t.Fatalf("expected formatted ontological brief, got %q", got)
	}

	// 2. detectFakeNodeTestRunner, detectClassicScriptESMSyntax, projectUsesPackageESM
	if msg := detectFakeNodeTestRunner("app.test.js", "try { run(); } catch (e) { console.error(e); }"); msg == "" {
		t.Fatalf("expected fake node test runner warning")
	}
	if msg := detectFakeNodeTestRunner("app.test.js", "const test = require('node:test');"); msg != "" {
		t.Fatalf("unexpected warning for valid node:test runner: %s", msg)
	}
	if msg := detectClassicScriptESMSyntax(proj, "app.js", "export function foo() {}\n"); msg == "" {
		t.Fatalf("expected classic script ESM syntax warning")
	}
	_ = os.WriteFile(filepath.Join(proj, "package.json"), []byte(`{"type":"module"}`), 0o644)
	if !projectUsesPackageESM(proj) {
		t.Fatalf("expected projectUsesPackageESM=true")
	}
	if msg := detectClassicScriptESMSyntax(proj, "app.js", "export function foo() {}\n"); msg != "" {
		t.Fatalf("unexpected ESM warning when package.json sets type:module: %s", msg)
	}

	// 3. LlamaCppBackend.Chat (content JSON, tool_calls, and HTTP error)
	var llmMode string
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch llmMode {
		case "err":
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":"upstream failed"}`))
		case "tools":
			_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a.txt\"}"}}]}}]}`))
		default:
			_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"Result: {\"action\":\"finish\",\"summary\":\"done\"}"}}]}`))
		}
	}))
	defer llmSrv.Close()
	lb := NewLlamaCppBackend(llmSrv.URL, "")
	llmMode = "json"
	out, err := lb.Chat(ctx, "qwen3:14b", []OllamaMessage{{Role: "system", Content: "sys"}, {Role: "user", Content: "hi"}}, map[string]any{
		"temperature": 0.2,
		"max_tokens":  256,
		"tools":       []ToolDefinition{{Name: "read_file", Description: "read"}},
	})
	if err != nil || !strings.Contains(out, `"action":"finish"`) {
		t.Fatalf("LlamaCppBackend.Chat json path failed: out=%q err=%v", out, err)
	}
	llmMode = "tools"
	outTools, err := lb.Chat(ctx, "qwen3:14b", []OllamaMessage{{Role: "user", Content: "read"}}, nil)
	if err != nil || !strings.Contains(outTools, "read_file") {
		t.Fatalf("LlamaCppBackend.Chat tools path failed: out=%q err=%v", outTools, err)
	}
	llmMode = "err"
	if _, err := lb.Chat(ctx, "qwen3:14b", []OllamaMessage{{Role: "user", Content: "fail"}}, nil); err == nil {
		t.Fatalf("expected error from LlamaCppBackend.Chat on 502")
	}

	// 4. loopbackOnlyDialContext & publicOnlyDialContext SSRF guards
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	if _, err := loopbackOnlyDialContext(ctx, "tcp", "no-port"); err == nil {
		t.Fatalf("expected error on missing port")
	}
	if _, err := loopbackOnlyDialContext(ctx, "tcp", "8.8.8.8:80"); err == nil {
		t.Fatalf("expected SSRF block on non-loopback IP")
	}
	if _, err := loopbackOnlyDialContext(ctx, "tcp", "example.com:80"); err == nil {
		t.Fatalf("expected SSRF block on non-loopback hostname")
	}
	if c, err := loopbackOnlyDialContext(ctx, "tcp", ln.Addr().String()); err != nil {
		t.Fatalf("expected loopback IP dial to succeed: %v", err)
	} else {
		_ = c.Close()
	}
	_, portStr, _ := net.SplitHostPort(ln.Addr().String())
	if c, err := loopbackOnlyDialContext(ctx, "tcp", "localhost:"+portStr); err == nil {
		_ = c.Close()
	}
	if _, err := publicOnlyDialContext(ctx, "tcp", "no-port"); err == nil {
		t.Fatalf("expected error on missing port in publicOnlyDialContext")
	}
	if _, err := publicOnlyDialContext(ctx, "tcp", "127.0.0.1:80"); err == nil {
		t.Fatalf("expected private IP block for 127.0.0.1")
	}
	if _, err := publicOnlyDialContext(ctx, "tcp", "10.0.0.1:80"); err == nil {
		t.Fatalf("expected private IP block for 10.0.0.1")
	}
	if _, err := publicOnlyDialContext(ctx, "tcp", "localhost:80"); err == nil {
		t.Fatalf("expected localhost DNS resolution block in publicOnlyDialContext")
	}

	// 5. HookVetoError.Error & hookToolMatches
	var nilVeto *HookVetoError
	if nilVeto.Error() != "" {
		t.Fatalf("expected empty string for nil HookVetoError")
	}
	v1 := &HookVetoError{Event: HookEventPreToolUse, ExitCode: 2}
	if !strings.Contains(v1.Error(), "exit code 2") {
		t.Fatalf("unexpected default veto error: %q", v1.Error())
	}
	v2 := &HookVetoError{Event: HookEventPreToolUse, HookName: "guard", Reason: "denied"}
	if !strings.Contains(v2.Error(), "guard") || !strings.Contains(v2.Error(), "denied") {
		t.Fatalf("unexpected named veto error: %q", v2.Error())
	}
	if !hookToolMatches("*", "write_file") || !hookToolMatches("write_*", "write_file") || hookToolMatches("read_file", "write_file") {
		t.Fatalf("hookToolMatches mismatch")
	}

	// 6. ensureSelectedEditingEngineRuntime
	cfgNative := defaultConfig()
	cfgNative.EditingEngine = editingEngineNative
	if _, detail, err := ensureSelectedEditingEngineRuntime(ctx, cfgNative); err != nil || detail == "" {
		t.Fatalf("native runtime check failed: %q %v", detail, err)
	}
	cfgDisabled := defaultConfig()
	cfgDisabled.EditingEngine = editingEngineAider
	cfgDisabled.AiderEnabled = false
	if outCfg, _, err := ensureSelectedEditingEngineRuntime(ctx, cfgDisabled); err != nil || outCfg.EditingEngine != editingEngineNative {
		t.Fatalf("disabled aider should fall back to native: cfg=%q err=%v", outCfg.EditingEngine, err)
	}
	cfgNoAuto := defaultConfig()
	cfgNoAuto.EditingEngine = editingEngineAider
	cfgNoAuto.AiderEnabled = true
	cfgNoAuto.AiderAutoInstall = false
	cfgNoAuto.AiderExecutable = filepath.Join(proj, "nonexistent-aider.exe")
	_, _, _ = ensureSelectedEditingEngineRuntime(ctx, cfgNoAuto)
	cfgNoDL := cfgNoAuto
	cfgNoDL.AiderAutoInstall = true
	cfgNoDL.SetupDownloadsEnabled = false
	_, _, _ = ensureSelectedEditingEngineRuntime(ctx, cfgNoDL)

	// 7. childRoleDisplayName, childBudgetDetail, builtinMCPInstructions, toolInventorySummary
	for _, lang := range []string{"de", "en"} {
		c := defaultConfig()
		c.Language = lang
		for _, role := range []AgentRole{AgentRolePlanner, AgentRoleReviewer, AgentRoleBuilder, AgentRoleIntegrator, AgentRoleTestAgent, AgentRoleExplorer} {
			if childRoleDisplayName(c, role) == "" {
				t.Fatalf("empty display name for %s/%s", lang, role)
			}
		}
		if childBudgetDetail(c, AgentBudget{ModelCalls: 10, ToolCalls: 20, EstimatedTokenBudget: 1000}, AgentUsage{ModelCalls: 2}) == "" {
			t.Fatalf("empty childBudgetDetail")
		}
		for _, preset := range []string{"filesystem", "powershell", "git", "other"} {
			_ = builtinMCPInstructions(preset, c)
		}
	}
	cfgNoDisc := defaultConfig()
	cfgNoDisc.AutoDiscoverTools = false
	if !strings.Contains(toolInventorySummary(proj, cfgNoDisc), "deaktiviert") {
		t.Fatalf("expected disabled toolInventorySummary message")
	}
	cfgDisc := defaultConfig()
	cfgDisc.AutoDiscoverTools = true
	if toolInventorySummary(proj, cfgDisc) == "" {
		t.Fatalf("expected non-empty toolInventorySummary")
	}

	// 8. readGitHeadFast (missing, detached, resolved ref, unborn ref)
	gitDir := t.TempDir()
	if readGitHeadFast(gitDir) != "" {
		t.Fatalf("expected empty head without .git")
	}
	_ = os.MkdirAll(filepath.Join(gitDir, ".git", "refs", "heads"), 0o755)
	_ = os.WriteFile(filepath.Join(gitDir, ".git", "HEAD"), []byte("deadbeef123456\n"), 0o644)
	if got := readGitHeadFast(gitDir); got != "deadbeef123456" {
		t.Fatalf("expected detached head, got %q", got)
	}
	_ = os.WriteFile(filepath.Join(gitDir, ".git", "HEAD"), []byte("ref: refs/heads/unborn\n"), 0o644)
	if got := readGitHeadFast(gitDir); got != "refs/heads/unborn" {
		t.Fatalf("expected unborn ref path, got %q", got)
	}
	_ = os.WriteFile(filepath.Join(gitDir, ".git", "refs", "heads", "main"), []byte("cafebabe987654\n"), 0o644)
	_ = os.WriteFile(filepath.Join(gitDir, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644)
	if got := readGitHeadFast(gitDir); got != "cafebabe987654" {
		t.Fatalf("expected resolved main ref, got %q", got)
	}

	// 9. E2EE SafetyFingerprint & RelayWorkstationBridge.HandledFrames
	kpA, err := GenerateRelayKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	kpB, err := GenerateRelayKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	keys, err := DeriveRelaySessionKeys(kpA.Private, kpB.Public, "sess-cov-12345678", RelayRoleWorkstation)
	if err != nil {
		t.Fatal(err)
	}
	cs, err := NewRelayCipherState(keys, RelayRoleWorkstation)
	if err != nil {
		t.Fatal(err)
	}
	if cs.SafetyFingerprint() == "" {
		t.Fatalf("expected non-empty SafetyFingerprint")
	}
	bridge := &RelayWorkstationBridge{}
	if bridge.HandledFrames() != 0 {
		t.Fatalf("expected 0 HandledFrames")
	}

	// 10. MissionRecoveryContinuationMaterialization, StartMissionRecoveryContinuation, handleDesktopMissionRecoverySnapshot
	state := NewAppState(cfg, NewOllamaClient())
	state.Project = proj
	_, _ = state.MissionRecoveryContinuationMaterialization("missing-run", "task-1")
	_, _ = state.StartMissionRecoveryContinuation(ctx, "missing-run", "task-1", MissionRecoveryContinuationPreconditions{})

	rrM := httptest.NewRecorder()
	handleDesktopMissionRecoverySnapshot(rrM, httptest.NewRequest(http.MethodPost, "/api/mission-recovery", nil), nil)
	if rrM.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", rrM.Code)
	}
	rrNF := httptest.NewRecorder()
	handleDesktopMissionRecoverySnapshot(rrNF, httptest.NewRequest(http.MethodGet, "/api/mission-recovery?mission_id=m1", nil), func(string) (DesktopMissionRecoverySnapshot, error) {
		return DesktopMissionRecoverySnapshot{}, errDesktopMissionRecoveryNotFound
	})
	if rrNF.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d", rrNF.Code)
	}
	rrCF := httptest.NewRecorder()
	handleDesktopMissionRecoverySnapshot(rrCF, httptest.NewRequest(http.MethodGet, "/api/mission-recovery?run_id=r1", nil), func(string) (DesktopMissionRecoverySnapshot, error) {
		return DesktopMissionRecoverySnapshot{}, errors.New("stale")
	})
	if rrCF.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d", rrCF.Code)
	}

	// 11. RemoteServer.handlePairStatus + Server.handleShutdown + handleAiderSetup + handleAiderUndo
	rs := NewRemoteServer(state)
	rrP1 := httptest.NewRecorder()
	rs.handlePairStatus(rrP1, httptest.NewRequest(http.MethodPost, "/remote/api/pair/status", nil))
	if rrP1.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405")
	}
	rrP2 := httptest.NewRecorder()
	rs.handlePairStatus(rrP2, httptest.NewRequest(http.MethodGet, "/remote/api/pair/status", nil))
	if rrP2.Code != http.StatusBadRequest {
		t.Fatalf("expected 400")
	}
	rrP3 := httptest.NewRecorder()
	rs.handlePairStatus(rrP3, httptest.NewRequest(http.MethodGet, "/remote/api/pair/status?request_id=none", nil))
	if rrP3.Code != http.StatusOK || !strings.Contains(rrP3.Body.String(), "expired") {
		t.Fatalf("expected expired status, got %d %s", rrP3.Code, rrP3.Body.String())
	}
	state.mu.Lock()
	state.PendingRemotePairings["req-approved"] = &PendingRemotePairing{ID: "req-approved", Status: "approved", Token: "tok", ExpiresAt: time.Now().Add(time.Minute), DoneCh: make(chan struct{})}
	state.PendingRemotePairings["req-rejected"] = &PendingRemotePairing{ID: "req-rejected", Status: "rejected", ExpiresAt: time.Now().Add(time.Minute), DoneCh: make(chan struct{})}
	state.PendingRemotePairings["req-expired"] = &PendingRemotePairing{ID: "req-expired", Status: "pending", ExpiresAt: time.Now().Add(-time.Minute), DoneCh: make(chan struct{})}
	state.mu.Unlock()
	for _, rid := range []string{"req-approved", "req-rejected", "req-expired"} {
		rr := httptest.NewRecorder()
		rs.handlePairStatus(rr, httptest.NewRequest(http.MethodGet, "/remote/api/pair/status?request_id="+rid, nil))
		if rr.Code != http.StatusOK {
			t.Fatalf("pair status %s failed: %d", rid, rr.Code)
		}
	}

	srv := NewServer(state)
	rrSD := httptest.NewRecorder()
	srv.handleShutdown(rrSD, httptest.NewRequest(http.MethodGet, "/api/shutdown", nil))
	if rrSD.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on GET /api/shutdown")
	}
	rrAS1 := httptest.NewRecorder()
	srv.handleAiderSetup(rrAS1, httptest.NewRequest(http.MethodGet, "/api/aider/setup", nil))
	if rrAS1.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on GET /api/aider/setup")
	}
	rrAS2 := httptest.NewRecorder()
	srv.handleAiderSetup(rrAS2, httptest.NewRequest(http.MethodPost, "/api/aider/setup", strings.NewReader("{bad")))
	if rrAS2.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on bad JSON")
	}
	rrAS3 := httptest.NewRecorder()
	srv.handleAiderSetup(rrAS3, httptest.NewRequest(http.MethodPost, "/api/aider/setup", strings.NewReader(`{"action":"unknown"}`)))
	if rrAS3.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on unsupported aider action")
	}
	rrAU1 := httptest.NewRecorder()
	srv.handleAiderUndo(rrAU1, httptest.NewRequest(http.MethodGet, "/api/aider/undo", nil))
	if rrAU1.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on GET /api/aider/undo")
	}
	rrAU2 := httptest.NewRecorder()
	srv.handleAiderUndo(rrAU2, httptest.NewRequest(http.MethodPost, "/api/aider/undo", nil))
	if rrAU2.Code != http.StatusConflict {
		t.Fatalf("expected 409 when no aider backup exists, got %d", rrAU2.Code)
	}
	state.mu.Lock()
	state.Running = true
	state.mu.Unlock()
	rrASRun := httptest.NewRecorder()
	srv.handleAiderSetup(rrASRun, httptest.NewRequest(http.MethodPost, "/api/aider/setup", strings.NewReader(`{"action":"test"}`)))
	if rrASRun.Code != http.StatusConflict {
		t.Fatalf("expected 409 when running")
	}
	rrAURun := httptest.NewRecorder()
	srv.handleAiderUndo(rrAURun, httptest.NewRequest(http.MethodPost, "/api/aider/undo", nil))
	if rrAURun.Code != http.StatusConflict {
		t.Fatalf("expected 409 on undo when running")
	}
	state.mu.Lock()
	state.Running = false
	state.Project = ""
	state.mu.Unlock()
	rrAUNoProj := httptest.NewRecorder()
	srv.handleAiderUndo(rrAUNoProj, httptest.NewRequest(http.MethodPost, "/api/aider/undo", nil))
	if rrAUNoProj.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on undo with no project")
	}
}

func TestCoverageBoost_CIUncoveredCorePathsPart2(t *testing.T) {
	ctx := context.Background()
	proj := t.TempDir()
	cfg := defaultConfig()
	cfg.RootProjectDir = filepath.Dir(proj)

	// 1. normalizeZeroCGOLang (all branches) + ParseCSTPureGo Go cognitive complexity (all AST control-flow branches)
	for _, sample := range []string{"a.go", "a.py", "a.rs", "a.ts", "a.js", "a.c", "a.cpp", "a.cs", "a.java", "a.kt", "a.sql", "unknown.xyz", "python"} {
		_ = normalizeZeroCGOLang(sample)
	}
	complexGo := `package demo
func Complex(x any, ch chan int, items []int) int {
	total := 0
	if len(items) > 0 && x != nil || total == 0 {
		for i := 0; i < 3; i++ {
			for _, v := range items {
				switch v {
				case 1:
					total += 1
				default:
					total += 2
				}
			}
		}
	} else {
		switch t := x.(type) {
		case int:
			total += t
		default:
			select {
			case v := <-ch:
				total += v
			default:
			}
		}
	}
	return total
}
`
	res, ok := ParseCSTPureGo("go", complexGo)
	if !ok || len(res.Symbols) == 0 || res.Metrics.TotalCognitiveComplexity < 5 {
		t.Fatalf("expected complex Go CST metrics, got ok=%v res=%+v", ok, res)
	}

	// 2. EgressProxy.resolveAndValidateHost (all branches)
	ep := &EgressProxy{cfg: EgressProxyConfig{}}
	if _, _, err := ep.resolveAndValidateHost(ctx, "127.0.0.1"); err == nil {
		t.Fatalf("expected private IP blocked")
	}
	if ip, _, err := ep.resolveAndValidateHost(ctx, "93.184.216.34"); err != nil || ip == nil {
		t.Fatalf("expected public IP allowed, got err=%v", err)
	}
	epErr := &EgressProxy{cfg: EgressProxyConfig{LookupIP: func(context.Context, string) ([]net.IP, error) { return nil, errors.New("dns fail") }}}
	if _, _, err := epErr.resolveAndValidateHost(ctx, "example.test"); err == nil {
		t.Fatalf("expected DNS error")
	}
	epEmpty := &EgressProxy{cfg: EgressProxyConfig{LookupIP: func(context.Context, string) ([]net.IP, error) { return nil, nil }}}
	if _, _, err := epEmpty.resolveAndValidateHost(ctx, "example.test"); err == nil {
		t.Fatalf("expected empty DNS error")
	}
	epPriv := &EgressProxy{cfg: EgressProxyConfig{LookupIP: func(context.Context, string) ([]net.IP, error) { return []net.IP{net.ParseIP("10.0.0.5")}, nil }}}
	if _, _, err := epPriv.resolveAndValidateHost(ctx, "example.test"); err == nil {
		t.Fatalf("expected private resolved IP blocked")
	}
	epPub := &EgressProxy{cfg: EgressProxyConfig{LookupIP: func(context.Context, string) ([]net.IP, error) { return []net.IP{net.ParseIP("93.184.216.34")}, nil }}}
	if ip, _, err := epPub.resolveAndValidateHost(ctx, "example.test"); err != nil || ip.String() != "93.184.216.34" {
		t.Fatalf("expected public resolved IP, got %v %v", ip, err)
	}

	// 3. LlamaCppBackend.Health & Tags (with auth token + error branches)
	var healthMode string
	hSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			if healthMode == "ok" {
				w.WriteHeader(http.StatusOK)
				return
			}
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if r.URL.Path == "/v1/models" {
			switch healthMode {
			case "badmodels":
				w.WriteHeader(http.StatusInternalServerError)
			case "badjson":
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("{bad"))
			default:
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"data":[{"id":"qwen3-14b","created":1700000000}]}`))
			}
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer hSrv.Close()
	lb := NewLlamaCppBackend(hSrv.URL, "secret-bearer")
	healthMode = "ok"
	if ok, _, err := lb.Health(ctx); !ok || err != nil {
		t.Fatalf("LlamaCppBackend.Health ok failed: ok=%v err=%v", ok, err)
	}
	if models, err := lb.Tags(ctx); err != nil || len(models) != 1 || models[0].Name != "qwen3-14b" {
		t.Fatalf("LlamaCppBackend.Tags failed: %v %v", models, err)
	}
	healthMode = "badmodels"
	if _, err := lb.Tags(ctx); err == nil {
		t.Fatalf("expected error on 500 /v1/models")
	}
	healthMode = "badjson"
	if _, err := lb.Tags(ctx); err == nil {
		t.Fatalf("expected error on bad JSON /v1/models")
	}
	lbDown := NewLlamaCppBackend("http://127.0.0.1:1", "tok")
	lbDown.HTTP = &http.Client{Timeout: 200 * time.Millisecond}
	_, _, _ = lbDown.Health(ctx)

	// 4. Server.handleProjectQuarantineList & handleProjectQuarantineAction
	state := NewAppState(cfg, NewOllamaClient())
	state.Project = proj
	srv := NewServer(state)
	rrQL1 := httptest.NewRecorder()
	srv.handleProjectQuarantineList(rrQL1, httptest.NewRequest(http.MethodPost, "/api/projects/quarantine", nil))
	if rrQL1.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405")
	}
	rrQL2 := httptest.NewRecorder()
	srv.handleProjectQuarantineList(rrQL2, httptest.NewRequest(http.MethodGet, "/api/projects/quarantine", nil))
	if rrQL2.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rrQL2.Code)
	}
	rrQA1 := httptest.NewRecorder()
	srv.handleProjectQuarantineAction(rrQA1, httptest.NewRequest(http.MethodGet, "/api/projects/quarantine/action", nil))
	if rrQA1.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405")
	}
	rrQA2 := httptest.NewRecorder()
	srv.handleProjectQuarantineAction(rrQA2, httptest.NewRequest(http.MethodPost, "/api/projects/quarantine/action", strings.NewReader("{bad")))
	if rrQA2.Code != http.StatusBadRequest {
		t.Fatalf("expected 400")
	}
	rrQA3 := httptest.NewRecorder()
	srv.handleProjectQuarantineAction(rrQA3, httptest.NewRequest(http.MethodPost, "/api/projects/quarantine/action", strings.NewReader(`{"action":"restore","id":"../bad"}`)))
	if rrQA3.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid quarantine id, got %d", rrQA3.Code)
	}
	rrQA4 := httptest.NewRecorder()
	srv.handleProjectQuarantineAction(rrQA4, httptest.NewRequest(http.MethodPost, "/api/projects/quarantine/action", strings.NewReader(`{"action":"drop","id":"valid-id-1234"}`)))
	if rrQA4.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on disallowed quarantine action, got %d", rrQA4.Code)
	}
	rrQA5 := httptest.NewRecorder()
	srv.handleProjectQuarantineAction(rrQA5, httptest.NewRequest(http.MethodPost, "/api/projects/quarantine/action", strings.NewReader(`{"action":"restore","id":"missing-id-1234"}`)))
	if rrQA5.Code != http.StatusConflict {
		t.Fatalf("expected 409 on missing quarantine id, got %d", rrQA5.Code)
	}

	// 5. deriveMutationMissionOutcome (all outcome branches)
	tracker := newAgentMissionBudgetTracker(AgentBudget{ModelCalls: 10, ToolCalls: 10, EstimatedTokenBudget: 1000}, time.Now())
	if st, _, _ := deriveMutationMissionOutcome(AgentTaskGraph{}, AgentScheduledRun{}, context.Canceled, AgentMissionAccounting{}, tracker, nil, ""); st != AgentMissionCancelled {
		t.Fatalf("expected canceled, got %s", st)
	}
	if st, _, _ := deriveMutationMissionOutcome(AgentTaskGraph{}, AgentScheduledRun{}, errors.New("boom"), AgentMissionAccounting{}, tracker, nil, ""); st != AgentMissionFailed {
		t.Fatalf("expected failed on runtime err, got %s", st)
	}
	if st, _, _ := deriveMutationMissionOutcome(AgentTaskGraph{}, AgentScheduledRun{}, nil, AgentMissionAccounting{}, tracker, nil, "halted"); st != AgentMissionFailed {
		t.Fatalf("expected failed on replanHaltReason, got %s", st)
	}
	gSuperseded := AgentTaskGraph{Tasks: []AgentTask{
		{ID: "t1", State: AgentTaskFailed},
		{ID: "t2", State: AgentTaskCancelled, StateReason: "Superseded by repair cycle 1"},
		{ID: "t3", State: AgentTaskCompleted},
	}}
	if st, _, _ := deriveMutationMissionOutcome(gSuperseded, AgentScheduledRun{}, nil, AgentMissionAccounting{}, tracker, []*ReplanRecord{nil, {OriginalTaskID: "t1"}}, ""); st != AgentMissionSucceeded {
		t.Fatalf("expected succeeded with superseded tasks, got %s", st)
	}
	if st, _, _ := deriveMutationMissionOutcome(AgentTaskGraph{Tasks: []AgentTask{{ID: "c1", State: AgentTaskCancelled}}}, AgentScheduledRun{}, nil, AgentMissionAccounting{}, tracker, nil, ""); st != AgentMissionCancelled {
		t.Fatalf("expected cancelled task outcome, got %s", st)
	}
	if st, _, _ := deriveMutationMissionOutcome(AgentTaskGraph{Tasks: []AgentTask{{ID: "b1", State: AgentTaskFailed, Result: AgentResult{Status: AgentResultBudgetExhausted}}}}, AgentScheduledRun{}, nil, AgentMissionAccounting{}, tracker, nil, ""); st != AgentMissionFailed {
		t.Fatalf("expected budget-exhausted task failure, got %s", st)
	}
	if st, _, _ := deriveMutationMissionOutcome(AgentTaskGraph{Tasks: []AgentTask{{ID: "f1", State: AgentTaskBlocked}}}, AgentScheduledRun{}, nil, AgentMissionAccounting{}, tracker, nil, ""); st != AgentMissionFailed {
		t.Fatalf("expected blocked task failure, got %s", st)
	}
	if st, _, _ := deriveMutationMissionOutcome(AgentTaskGraph{}, AgentScheduledRun{}, nil, AgentMissionAccounting{}, tracker, nil, ""); st != AgentMissionFailed {
		t.Fatalf("expected incomplete mission failure on empty graph, got %s", st)
	}

	// 6. extractAttachmentText (.docx, .pptx, .xlsx, .zip, .pdf fallback, unknown binary)
	makeZipBytes := func(entryName, body string) []byte {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		fw, _ := zw.Create(entryName)
		_, _ = fw.Write([]byte(body))
		_ = zw.Close()
		return buf.Bytes()
	}
	if txt, kind := extractAttachmentText(ctx, "doc.docx", "application/octet-stream", makeZipBytes("word/document.xml", "<w:t>Hello Docx</w:t>"), ""); kind != "DOCX-Text" || !strings.Contains(txt, "Hello Docx") {
		t.Fatalf("docx extract failed: %q %q", kind, txt)
	}
	if txt, kind := extractAttachmentText(ctx, "deck.pptx", "application/octet-stream", makeZipBytes("ppt/slides/slide1.xml", "<a:t>Hello Slide</a:t>"), ""); kind != "PPTX-Text" || !strings.Contains(txt, "Hello Slide") {
		t.Fatalf("pptx extract failed: %q %q", kind, txt)
	}
	if txt, kind := extractAttachmentText(ctx, "sheet.xlsx", "application/octet-stream", makeZipBytes("xl/sharedStrings.xml", "<t>Hello Cell</t>"), ""); kind != "XLSX-Text" || !strings.Contains(txt, "Hello Cell") {
		t.Fatalf("xlsx extract failed: %q %q", kind, txt)
	}
	if txt, kind := extractAttachmentText(ctx, "pkg.zip", "application/octet-stream", makeZipBytes("readme.txt", "hi"), ""); kind != "Archivinhalt" || !strings.Contains(txt, "readme.txt") {
		t.Fatalf("zip extract failed: %q %q", kind, txt)
	}
	pdfFake := append([]byte{0x25, 0x50, 0x44, 0x46, 0x00, 0xff}, []byte(strings.Repeat("Printable PDF Content Block ", 6))...)
	if txt, kind := extractAttachmentText(ctx, "sample.pdf", "application/pdf", pdfFake, filepath.Join(proj, "nonexistent.pdf")); kind == "" || txt == "" {
		t.Fatalf("pdf fallback extract failed: %q %q", kind, txt)
	}
	if txt, kind := extractAttachmentText(ctx, "blob.bin", "application/octet-stream", []byte{0, 1, 2, 255}, ""); txt != "" || kind != "" {
		t.Fatalf("expected empty extract for unknown binary")
	}

	// 7. resolveMCPHeaders (github preset + AuthEnv)
	t.Setenv("TEST_GH_TOKEN_COV", "ghp_cov_12345")
	hdrs := resolveMCPHeaders(ctx, cfg, proj, MCPServerConfig{
		Preset:  "github",
		AuthEnv: "TEST_GH_TOKEN_COV",
		Headers: map[string]string{"Authorization": "Bearer ${TEST_GH_TOKEN_COV}", "X-Proj": "${PROJECT}"},
	})
	if hdrs["Authorization"] != "Bearer ghp_cov_12345" {
		t.Fatalf("expected resolved github token header, got %#v", hdrs)
	}
}
