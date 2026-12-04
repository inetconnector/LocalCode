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
	"sync"
	"testing"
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
