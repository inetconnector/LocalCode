// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fileURIForTest(path string) string {
	slash := filepath.ToSlash(path)
	if !strings.HasPrefix(slash, "/") {
		slash = "/" + slash
	}
	return (&url.URL{Scheme: "file", Path: slash}).String()
}

func TestMasterplanBAtomicLSPWorkspaceEditAndRollback(t *testing.T) {
	root := t.TempDir()
	f1 := filepath.Join(root, "alpha.go")
	f2 := filepath.Join(root, "beta.go")
	if err := os.WriteFile(f1, []byte("package demo\n\nfunc OldName() int { return 1 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte("package demo\n\nfunc Caller() int { return OldName() }\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	edit := LSPWorkspaceEdit{
		Changes: map[string][]LSPTextEdit{
			fileURIForTest(f1): {
				{Range: LSPRange{Start: LSPPosition{Line: 2, Character: 5}, End: LSPPosition{Line: 2, Character: 12}}, NewText: "NewName"},
			},
			fileURIForTest(f2): {
				{Range: LSPRange{Start: LSPPosition{Line: 2, Character: 27}, End: LSPPosition{Line: 2, Character: 34}}, NewText: "NewName"},
			},
		},
	}
	report, err := ApplyLSPWorkspaceEditAtomically(root, edit)
	if err != nil {
		t.Fatalf("ApplyLSPWorkspaceEditAtomically failed: %v", err)
	}
	if report.TotalEdits != 2 || len(report.ModifiedFiles) != 2 {
		t.Fatalf("unexpected edit report: %+v", report)
	}
	b1, _ := os.ReadFile(f1)
	b2, _ := os.ReadFile(f2)
	if !strings.Contains(string(b1), "func NewName()") || !strings.Contains(string(b2), "return NewName()") {
		t.Fatalf("edits not applied cleanly: f1=%q f2=%q", string(b1), string(b2))
	}

	// Verify atomic rollback when an edit escapes workspace root
	badEdit := LSPWorkspaceEdit{
		Changes: map[string][]LSPTextEdit{
			fileURIForTest(f1): {
				{Range: LSPRange{Start: LSPPosition{Line: 2, Character: 5}, End: LSPPosition{Line: 2, Character: 12}}, NewText: "Corrupted"},
			},
			fileURIForTest(filepath.Join(root, "..", "escape.go")): {
				{Range: LSPRange{Start: LSPPosition{Line: 0, Character: 0}, End: LSPPosition{Line: 0, Character: 1}}, NewText: "X"},
			},
		},
	}
	if _, err := ApplyLSPWorkspaceEditAtomically(root, badEdit); err == nil {
		t.Fatalf("expected workspace containment error")
	}
	afterRollback, _ := os.ReadFile(f1)
	if string(afterRollback) != string(b1) {
		t.Fatalf("expected atomic rollback on f1, got %q", string(afterRollback))
	}
}

func TestMasterplanBCrossLanguageSCIPGraphAndAtomicFFIRename(t *testing.T) {
	root := t.TempDir()
	rustFile := filepath.Join(root, "lib.rs")
	goFile := filepath.Join(root, "bridge.go")
	pyFile := filepath.Join(root, "client.py")

	_ = os.WriteFile(rustFile, []byte("#[unsafe(no_mangle)]\npub extern \"C\" fn mica_legacy_probe(x: i32) -> i32 { x }\n"), 0o600)
	_ = os.WriteFile(goFile, []byte("package main\nimport \"syscall\"\nvar dll = syscall.NewLazyDLL(\"mica_ffi.dll\")\nvar proc = dll.NewProc(\"mica_legacy_probe\")\n"), 0o600)
	_ = os.WriteFile(pyFile, []byte("import ctypes\ndef call_probe(lib):\n    return lib.mica_legacy_probe(42)\n"), 0o600)

	graph, err := BuildCrossLangSCIPGraph(root)
	if err != nil {
		t.Fatalf("BuildCrossLangSCIPGraph failed: %v", err)
	}
	if len(graph.Edges) == 0 {
		t.Fatalf("expected cross-language FFI edge between Rust and Go, got %+v", graph)
	}

	renameRes, err := CrossLanguageAtomicRename(root, "mica_legacy_probe", "mica_verified_probe")
	if err != nil {
		t.Fatalf("CrossLanguageAtomicRename failed: %v", err)
	}
	if len(renameRes.UpdatedFiles) != 3 || len(renameRes.LanguagesTouch) != 3 {
		t.Fatalf("expected 3 files across 3 languages updated, got %+v", renameRes)
	}
	for _, p := range []string{rustFile, goFile, pyFile} {
		data, _ := os.ReadFile(p)
		if !strings.Contains(string(data), "mica_verified_probe") || strings.Contains(string(data), "mica_legacy_probe") {
			t.Fatalf("file %s not cleanly renamed: %s", p, string(data))
		}
	}
}

func TestMasterplanBWriteLSPProtocolMethodsAndResourceOps(t *testing.T) {
	root := t.TempDir()
	// 1. Test documentChanges: create -> text edit -> rename -> delete
	createdPath := filepath.Join(root, "created.go")
	renamedPath := filepath.Join(root, "renamed.go")
	docEdit := LSPWorkspaceEdit{
		DocumentChanges: []LSPDocumentChange{
			{Kind: "create", URI: fileURIForTest(createdPath)},
			{
				TextDocument: &LSPTextDocumentIdentifier{URI: fileURIForTest(createdPath)},
				Edits: []LSPTextEdit{
					{Range: LSPRange{Start: LSPPosition{Line: 0, Character: 0}, End: LSPPosition{Line: 0, Character: 0}}, NewText: "package demo\n"},
				},
			},
			{Kind: "rename", OldURI: fileURIForTest(createdPath), NewURI: fileURIForTest(renamedPath)},
		},
	}
	rep, err := ApplyLSPWorkspaceEditAtomically(root, docEdit)
	if err != nil || len(rep.ModifiedFiles) == 0 {
		t.Fatalf("documentChanges create/edit/rename failed: err=%v rep=%+v", err, rep)
	}
	if data, err := os.ReadFile(renamedPath); err != nil || string(data) != "package demo\n" {
		t.Fatalf("expected renamed.go content, err=%v got=%q", err, string(data))
	}
	delEdit := LSPWorkspaceEdit{
		DocumentChanges: []LSPDocumentChange{{Kind: "delete", URI: fileURIForTest(renamedPath)}},
	}
	if _, err := ApplyLSPWorkspaceEditAtomically(root, delEdit); err != nil {
		t.Fatalf("documentChanges delete failed: %v", err)
	}
	if _, err := os.Stat(renamedPath); !os.IsNotExist(err) {
		t.Fatalf("expected renamed.go deleted")
	}

	// 2. Test all 13 ReSharper-core Write-LSP methods + server-initiated workspace/applyEdit over real JSON-RPC pipe
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	defer c2sR.Close()
	defer c2sW.Close()
	defer s2cR.Close()
	defer s2cW.Close()

	client := &lspClient{
		stdin:         c2sW,
		workspaceRoot: root,
		workspaceURI:  fileURIForTest(root),
		workspaceName: "demo",
		allowWrite:    true,
		incoming:      make(chan lspReadResult, 32),
	}
	go client.readLoop(bufio.NewReader(s2cR))

	targetFile := filepath.Join(root, "srv_edit.go")
	_ = os.WriteFile(targetFile, []byte("package demo\nfunc A() {}\n"), 0o600)
	targetURI := fileURIForTest(targetFile)

	// Fake in-process JSON-RPC LSP server handling all 13 methods + sending workspace/applyEdit
	go func() {
		r := bufio.NewReader(c2sR)
		sendMsg := func(payload any) {
			b, _ := json.Marshal(payload)
			_, _ = fmt.Fprintf(s2cW, "Content-Length: %d\r\n\r\n%s", len(b), string(b))
		}
		for {
			env, err := readLSPEnvelope(r)
			if err != nil {
				return
			}
			var id any
			_ = json.Unmarshal(env.ID, &id)
			switch env.Method {
			case "textDocument/rename":
				// First trigger server->client workspace/applyEdit to verify live write capability
				sendMsg(map[string]any{
					"jsonrpc": "2.0",
					"id":      9001,
					"method":  "workspace/applyEdit",
					"params": map[string]any{
						"label": "server-rename",
						"edit": map[string]any{
							"changes": map[string]any{
								targetURI: []map[string]any{
									{"range": map[string]any{"start": map[string]any{"line": 1, "character": 5}, "end": map[string]any{"line": 1, "character": 6}}, "newText": "B"},
								},
							},
						},
					},
				})
				// Read client's reply to workspace/applyEdit
				_, _ = readLSPEnvelope(r)
				sendMsg(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"changes": map[string]any{}}})
			case "textDocument/formatting", "textDocument/rangeFormatting":
				sendMsg(map[string]any{"jsonrpc": "2.0", "id": id, "result": []any{}})
			default:
				sendMsg(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"ok": true}})
			}
		}
	}()

	ctx := context.Background()
	rng := LSPRange{Start: LSPPosition{Line: 0, Character: 0}, End: LSPPosition{Line: 1, Character: 5}}
	if _, err := client.PrepareRename(ctx, targetURI, 1, 5); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Rename(ctx, targetURI, 1, 5, "B"); err != nil {
		t.Fatal(err)
	}
	gotSrv, _ := os.ReadFile(targetFile)
	if !strings.Contains(string(gotSrv), "func B()") {
		t.Fatalf("expected server-initiated workspace/applyEdit to rename A->B, got %q", string(gotSrv))
	}
	if _, err := client.CodeActions(ctx, targetURI, rng); err != nil {
		t.Fatal(err)
	}
	if _, err := client.ResolveCodeAction(ctx, json.RawMessage(`{"title":"fix"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := client.PullDiagnostics(ctx, targetURI); err != nil {
		t.Fatal(err)
	}
	if _, err := client.WorkspaceDiagnostics(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := client.PrepareTypeHierarchy(ctx, targetURI, 1, 5); err != nil {
		t.Fatal(err)
	}
	if _, err := client.TypeHierarchySupertypes(ctx, json.RawMessage(`{"name":"B"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := client.TypeHierarchySubtypes(ctx, json.RawMessage(`{"name":"B"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := client.InlayHints(ctx, targetURI, rng); err != nil {
		t.Fatal(err)
	}
	if _, err := client.SemanticTokensFull(ctx, targetURI); err != nil {
		t.Fatal(err)
	}
	if _, err := client.FormatDocument(ctx, targetURI, 4, true); err != nil {
		t.Fatal(err)
	}
	if _, err := client.FormatRange(ctx, targetURI, rng, 4, true); err != nil {
		t.Fatal(err)
	}
}
