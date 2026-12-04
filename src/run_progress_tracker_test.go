// SPDX-License-Identifier: Apache-2.0

package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeterministicRunProgressTrackerZeroExternalAI(t *testing.T) {
	isolateCoverageEnv(t)
	cfg := defaultConfig()
	cfg.Language = "de"
	state := NewAppState(cfg, NewOllamaClient())
	t.Cleanup(state.Close)

	// 1. Explicit numbered task extracts steps deterministically without any LLM call
	numberedTask := "1. Analysiere Codebasis\n2. Implementiere Patch\n3. Führe Tests aus\n4. Verifiziere Ergebnis"
	state.initRunProgress("run-det-1", numberedTask, taskIntent{Kind: "edit"}, cfg)
	if state.RunProgress == nil || len(state.RunProgress.Steps) != 4 {
		t.Fatalf("expected 4 deterministic steps, got %+v", state.RunProgress)
	}
	if state.RunProgress.Steps[0].Status != "in_progress" {
		t.Fatalf("expected step 0 in_progress, got %+v", state.RunProgress.Steps[0])
	}
	if len(state.RunProgress.DigestSHA256) != 64 {
		t.Fatalf("expected 64-hex SHA-256 digest, got %q", state.RunProgress.DigestSHA256)
	}

	// 2. Real tool lifecycle transitions advance steps and update compact activity & focus
	state.updateRunProgressForActionStart(AgentAction{Action: "replace_text", Path: "src/app.go", Message: "Update handler"}, cfg)
	if state.RunProgress.Steps[0].Status != "done" || state.RunProgress.Steps[1].Status != "in_progress" {
		t.Fatalf("expected edit action to complete step 0 and start step 1: %+v", state.RunProgress.Steps)
	}
	if !strings.Contains(state.RunProgress.LastActivity, "app.go") {
		t.Fatalf("expected compact activity to reference app.go, got %q", state.RunProgress.LastActivity)
	}

	state.updateRunProgressForActionStart(AgentAction{Action: "run_command", Command: "go test ./..."}, cfg)
	state.updateRunProgressForActionResult(AgentAction{Action: "run_command", Command: "go test ./..."}, true, cfg)
	if state.RunProgress.Steps[1].Status != "done" || state.RunProgress.Steps[2].Status != "in_progress" {
		t.Fatalf("expected test action to advance to verify step: %+v", state.RunProgress.Steps)
	}

	// 3. Finish cleanly completes all steps and produces a verified digest
	state.finishRunProgress("done", cfg)
	if state.RunProgress.Active {
		t.Fatal("expected Active=false after finish")
	}
	for i, s := range state.RunProgress.Steps {
		if s.Status != "done" {
			t.Fatalf("step %d not done after finish: %+v", i, s)
		}
	}

	// 4. Snapshot exposes run_progress on Desktop API
	desktop := NewServer(state)
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:32145/api/snapshot", nil)
	req.Host = "127.0.0.1:32145"
	desktop.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"run_progress"`) || !strings.Contains(rr.Body.String(), `"digest_sha256"`) {
		t.Fatalf("snapshot missing run_progress: code=%d body=%s", rr.Code, rr.Body.String())
	}

	// 5. Desktop and Mobile UIs contain deterministic checklist, activity row, focus line & overview rail
	indexBytes, err := os.ReadFile(filepath.Join("static", "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{
		`id="overviewRail"`,
		`id="railSubagentsBadge"`,
		`function renderLiveProgressBlock(`,
		`ag-checklist-card`,
		`ag-activity-row`,
		`ag-focus-line`,
		`ev.type==='progress_plan'`,
	} {
		if !strings.Contains(string(indexBytes), marker) {
			t.Fatalf("index.html missing deterministic progress UI marker %q", marker)
		}
	}

	remoteBytes, err := os.ReadFile(filepath.Join("static", "remote.html"))
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{
		`function renderMobileLiveProgress(`,
		`id="mobileLiveProgressChecklist"`,
		`ag-checklist-card`,
		`ev.type==='progress_plan'`,
		`snap.run_progress`,
	} {
		if !strings.Contains(string(remoteBytes), marker) {
			t.Fatalf("remote.html missing deterministic progress UI marker %q", marker)
		}
	}
}
