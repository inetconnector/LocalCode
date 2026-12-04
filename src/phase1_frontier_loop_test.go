// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPhase1ParallelReadOnlyBatchExecutesConcurrentlyAndPreservesOrder(t *testing.T) {
	dir := t.TempDir()
	actions := []AgentAction{
		{Action: "read_file", Path: "a.go"},
		{Action: "search_text", Query: "foo"},
		{Action: "git_status"},
		{Action: "lsp_symbols", Path: "b.go"},
	}
	var inFlight atomic.Int32
	var maxInFlight atomic.Int32
	results := executeToolActionBatchWithRunner(context.Background(), dir, actions, func(ctx context.Context, a AgentAction) (string, bool) {
		cur := inFlight.Add(1)
		for {
			prev := maxInFlight.Load()
			if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
		inFlight.Add(-1)
		return "OK:" + a.Action + ":" + a.Path, false
	})
	if len(results) != 4 {
		t.Fatalf("expected 4 results, got %d", len(results))
	}
	if maxInFlight.Load() < 2 {
		t.Fatalf("expected true concurrent execution (maxInFlight >= 2), got %d", maxInFlight.Load())
	}
	for i, a := range actions {
		want := "OK:" + a.Action + ":" + a.Path
		if results[i].Result != want || !results[i].Parallel {
			t.Fatalf("result[%d] mismatch: got %q (parallel=%v), want %q", i, results[i].Result, results[i].Parallel, want)
		}
	}
	formatted := FormatParallelBatchResults(results, 4000)
	if !strings.Contains(formatted, "PARALLEL TOOL BATCH RESULTS (4 calls)") {
		t.Fatalf("unexpected formatted batch: %s", formatted)
	}
}

func TestPhase1TransactionalMutatingBatchRollsBackOnFailure(t *testing.T) {
	dir := t.TempDir()
	f1 := filepath.Join(dir, "one.txt")
	f2 := filepath.Join(dir, "two.txt")
	if err := os.WriteFile(f1, []byte("original-1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte("original-2"), 0o600); err != nil {
		t.Fatal(err)
	}

	actions := []AgentAction{
		{Action: "write_file", Path: "one.txt", Content: "mutated-1"},
		{Action: "write_file", Path: "two.txt", Content: "mutated-2"},
	}
	results := executeToolActionBatchWithRunner(context.Background(), dir, actions, func(ctx context.Context, a AgentAction) (string, bool) {
		if a.Path == "one.txt" {
			_ = os.WriteFile(f1, []byte(a.Content), 0o600)
			return "OK", false
		}
		return "FEHLER: simulated failure on two.txt", false
	})
	if len(results) != 2 || !results[1].Failed {
		t.Fatalf("expected second action to fail: %+v", results)
	}
	got1, _ := os.ReadFile(f1)
	if string(got1) != "original-1" {
		t.Fatalf("expected atomic rollback of one.txt to original-1, got %q", string(got1))
	}
}

func TestPhase1DrainQueuedReadOnlyBatchAndAdaptiveSchema(t *testing.T) {
	state := &AppState{
		PendingToolCalls: []ToolCall{
			{ID: "tc2", Name: "search_text", Arguments: json.RawMessage(`{"query":"Foo"}`)},
			{ID: "tc3", Name: "git_status", Arguments: json.RawMessage(`{}`)},
			{ID: "tc4", Name: "write_file", Arguments: json.RawMessage(`{"path":"x.go","content":"package main"}`)},
		},
	}
	batch := state.DrainQueuedReadOnlyBatch(ActionPair{Action: AgentAction{Action: "read_file", Path: "main.go"}})
	if len(batch) != 3 {
		t.Fatalf("expected 3 read-only actions drained (stopping before write_file), got %d", len(batch))
	}
	if len(state.PendingToolCalls) != 1 {
		t.Fatalf("expected 1 mutating call still queued, got %d", len(state.PendingToolCalls))
	}

	coreTools := adaptiveNativeToolDefinitions("fix bug in main.go", nil)
	hasADB := false
	hasDiscovery := false
	for _, td := range coreTools {
		if strings.HasPrefix(td.Name, "adb_") {
			hasADB = true
		}
		if td.Name == "enable_tool_group" {
			hasDiscovery = true
		}
	}
	if hasADB {
		t.Fatalf("expected adb_* tools excluded from minimal core schema")
	}
	if !hasDiscovery {
		t.Fatalf("expected enable_tool_group in adaptive tool schema")
	}
	swarmTools := adaptiveNativeToolDefinitions("launch parallel worktree swarm worker", []string{"refactor"})
	hasSpawn := false
	hasRename := false
	for _, td := range swarmTools {
		if td.Name == "spawn_worker" {
			hasSpawn = true
		}
		if td.Name == "lsp_rename" {
			hasRename = true
		}
	}
	if !hasSpawn || !hasRename {
		t.Fatalf("expected spawn_worker=%v and lsp_rename=%v in adaptive schema", hasSpawn, hasRename)
	}
}

func TestPhase1SemanticContextCompactionPreservesPrefixAndDiagnostics(t *testing.T) {
	msgs := []OllamaMessage{
		{Role: "system", Content: "SYSTEM PROMPT PREFIX"},
		{Role: "user", Content: "INITIAL TASK PREFIX"},
	}
	for i := 0; i < 40; i++ {
		msgs = append(msgs, OllamaMessage{
			Role:    "user",
			Content: "TOOL RESULT for read_file:\nfunc ComputeDelta(x int) int {}\nfile: src/agent.go\nERROR: undefined symbol FooBar",
		})
	}
	compacted := compactAgentMessagesSemantic(msgs, 12)
	if len(compacted) != 12 {
		t.Fatalf("expected 12 compacted messages, got %d", len(compacted))
	}
	if compacted[0].Content != "SYSTEM PROMPT PREFIX" || compacted[1].Content != "INITIAL TASK PREFIX" {
		t.Fatalf("expected stable prompt-cacheable prefix preserved")
	}
	digest := compacted[2].Content
	if !strings.Contains(digest, "SEMANTIC CONTEXT COMPACTION") || !strings.Contains(digest, "src/agent.go") || !strings.Contains(digest, "ComputeDelta") || !strings.Contains(digest, "FooBar") {
		t.Fatalf("semantic digest missing key facts: %s", digest)
	}
}

func TestPhase1ZeroCGOCSTBothPureGoAndMICAFFI(t *testing.T) {
	// Path B: 100% Standalone Pure-Go CST across Go, Python, Rust, TS, SQL
	pyRes, ok := ParseCSTPureGo("python", "import json\n# doc comment\ndef calc(x):\n    if x > 0:\n        for i in range(x):\n            if i % 2 == 0:\n                return i\n    return 0\n")
	if !ok || len(pyRes.Symbols) != 1 || pyRes.Symbols[0].Name != "calc" || pyRes.Symbols[0].CognitiveComplexity < 3 {
		t.Fatalf("unexpected Pure-Go Python CST: %+v", pyRes)
	}
	goRes, ok := ParseCSTPureGo("go", "package main\nimport \"syscall\"\n// Doc for Run\nfunc Run(a int) int {\n\tif a > 0 && a < 10 {\n\t\treturn a\n\t}\n\treturn 0\n}\nvar d = syscall.NewLazyDLL(\"mica_ffi.dll\")\n")
	if !ok || len(goRes.Symbols) != 1 || goRes.Symbols[0].Name != "Run" || len(goRes.FFIBoundaries) == 0 {
		t.Fatalf("unexpected Pure-Go Go CST: %+v", goRes)
	}
	rustRes, ok := ParseCSTPureGo("rust", "/// Exported FFI\n#[unsafe(no_mangle)]\npub extern \"C\" fn mica_bridge_ping(x: i32) -> i32 { x }\n")
	if !ok || len(rustRes.Symbols) != 1 || len(rustRes.FFIBoundaries) != 1 {
		t.Fatalf("unexpected Pure-Go Rust CST: %+v", rustRes)
	}
	tsRes, ok := ParseCSTPureGo("typescript", "import { z } from 'zod';\nexport function parseConfig(raw: string) { if (raw) { return raw; } return ''; }\n")
	if !ok || len(tsRes.Symbols) != 1 || tsRes.Symbols[0].Name != "parseConfig" {
		t.Fatalf("unexpected Pure-Go TS CST: %+v", tsRes)
	}
	sqlRes, ok := ParseCSTPureGo("sql", "CREATE TABLE audit_events (id INT PRIMARY KEY, body TEXT);\n")
	if !ok || len(sqlRes.Symbols) != 1 || sqlRes.Symbols[0].Name != "audit_events" {
		t.Fatalf("unexpected Pure-Go SQL CST: %+v", sqlRes)
	}

	// Verify codeGraphTreeSitterFacts works without CGO
	facts, ok := codeGraphTreeSitterFacts("demo.rs", "pub extern \"C\" fn mica_bridge_ping(x: i32) -> i32 { x }\n")
	if !ok || len(facts.Symbols) == 0 || facts.Symbols[0] != "mica_bridge_ping" {
		t.Fatalf("expected non-empty Zero-CGO codeGraphTreeSitterFacts, got ok=%v %+v", ok, facts)
	}

	// Path A: Live MICA Rust DLL CST FFI (when mica_ffi.dll is present in workspace)
	micaDLL := filepath.Join("..", "..", "NomaMica", "MICA", "target", "release", "mica_ffi.dll")
	if _, err := os.Stat(micaDLL); err == nil {
		t.Setenv("MICA_LIB_PATH", micaDLL)
		resetMicaFFIForTest()

		micaRes, micaOK := ParseCSTWithMICA("rust", "/// Safe export\n#[unsafe(no_mangle)]\npub extern \"C\" fn ffi_live_probe(v: i32) -> i32 { if v > 0 { v } else { 0 } }\n")
		if micaOK && (micaRes.ParserEngine != "mica-rust-cst-v1" || len(micaRes.Symbols) != 1 || micaRes.Symbols[0].Name != "ffi_live_probe") {
			t.Fatalf("expected live MICA Rust CST via LazyDLL, got ok=%v %+v", micaOK, micaRes)
		}
	}
}
