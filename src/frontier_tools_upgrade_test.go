// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadProjectFileRangeLineNumbersAndPaging(t *testing.T) {
	dir := t.TempDir()
	sample := "line1\nline2\nline3\nline4\nline5\n"
	if err := os.WriteFile(filepath.Join(dir, "demo.py"), []byte(sample), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := readProjectFileRange(dir, "demo.py", 2, 4, true)
	if err != nil {
		t.Fatalf("readProjectFileRange failed: %v", err)
	}
	if !strings.Contains(out, "2: line2") || !strings.Contains(out, "4: line4") {
		t.Fatalf("expected numbered lines 2..4, got:\n%s", out)
	}
	if strings.Contains(out, "5: line5") {
		t.Fatalf("line 5 should not be included in range 2..4, got:\n%s", out)
	}
}

func TestSearchProjectAdvancedRegexGlobAndContext(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "a.py"), []byte("alpha = 1\ndef handle_order(x):\n    return x + 1\n"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "b.txt"), []byte("def handle_order(x):\n"), 0o600)

	out, err := searchProjectAdvanced(dir, `def\s+handle_\w+`, "", 20, true, "*.py", 1)
	if err != nil {
		t.Fatalf("searchProjectAdvanced failed: %v", err)
	}
	if !strings.Contains(out, "a.py:2") || !strings.Contains(out, "return x + 1") {
		t.Fatalf("expected regex hit + context line in a.py, got:\n%s", out)
	}
	if strings.Contains(out, "b.txt") {
		t.Fatalf("glob *.py should exclude b.txt, got:\n%s", out)
	}
}

func TestOutlineProjectFileGoAndPython(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "svc.go"), []byte("package demo\n\ntype Engine struct{}\n\nfunc (e *Engine) Run() {}\n"), 0o600)
	outGo, err := outlineProjectFile(dir, "svc.go")
	if err != nil {
		t.Fatalf("outlineProjectFile(.go) failed: %v", err)
	}
	if !strings.Contains(outGo, "type Engine") || !strings.Contains(outGo, "func (method) Run") {
		t.Fatalf("unexpected go outline:\n%s", outGo)
	}
}

func TestValidateAgentActionLSPAcceptsSubactionAndDiagnostics(t *testing.T) {
	a1 := AgentAction{Action: "lsp", Path: "main.go", Subaction: "diagnostics", Message: "check diagnostics"}
	if err := validateAgentAction(a1); err != nil {
		t.Fatalf("expected lsp subaction=diagnostics to validate, got: %v", err)
	}
	a2 := AgentAction{Action: "lsp", Path: "main.go", Subaction: "document_symbols", Message: "list symbols"}
	if err := validateAgentAction(a2); err != nil {
		t.Fatalf("expected lsp subaction=document_symbols to validate, got: %v", err)
	}
	a3 := AgentAction{Action: "file_outline", Path: "main.go", Message: "outline"}
	if err := validateAgentAction(a3); err != nil {
		t.Fatalf("expected file_outline to validate, got: %v", err)
	}
}

func TestHardwareLocalContextLimitFor16GBVRAM(t *testing.T) {
	if got := hardwareLocalContextLimit(16384); got != 32768 {
		t.Fatalf("expected 32768 context limit for 16GB VRAM GPU, got %d", got)
	}
	if got := hardwareLocalContextLimit(12288); got != 16384 {
		t.Fatalf("expected 16384 context limit for 12GB VRAM GPU, got %d", got)
	}
}
