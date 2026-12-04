// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// LSPPosition represents a 0-based line and character position in an LSP text document.
type LSPPosition struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

// LSPRange represents a half-open [Start, End) text range.
type LSPRange struct {
	Start LSPPosition `json:"start"`
	End   LSPPosition `json:"end"`
}

// LSPTextEdit represents a single deterministic text replacement inside a document.
type LSPTextEdit struct {
	Range   LSPRange `json:"range"`
	NewText string   `json:"newText"`
}

// LSPTextDocumentIdentifier identifies an LSP text document by URI.
type LSPTextDocumentIdentifier struct {
	URI     string `json:"uri"`
	Version *int   `json:"version,omitempty"`
}

// LSPDocumentChange supports TextDocumentEdit as well as CreateFile / RenameFile / DeleteFile resource ops.
type LSPDocumentChange struct {
	Kind         string                     `json:"kind,omitempty"` // create | rename | delete
	URI          string                     `json:"uri,omitempty"`
	OldURI       string                     `json:"oldUri,omitempty"`
	NewURI       string                     `json:"newUri,omitempty"`
	TextDocument *LSPTextDocumentIdentifier `json:"textDocument,omitempty"`
	Edits        []LSPTextEdit              `json:"edits,omitempty"`
}

// LSPWorkspaceEdit models the full LSP 3.17 WorkspaceEdit structure.
type LSPWorkspaceEdit struct {
	Changes         map[string][]LSPTextEdit `json:"changes,omitempty"`
	DocumentChanges []LSPDocumentChange      `json:"documentChanges,omitempty"`
}

// LSPApplyEditReport records SHA-256 before/after digests for every modified file in an atomic LSP transaction.
type LSPApplyEditReport struct {
	ModifiedFiles []string          `json:"modified_files"`
	BeforeSHA256  map[string]string `json:"before_sha256"`
	AfterSHA256   map[string]string `json:"after_sha256"`
	TotalEdits    int               `json:"total_edits"`
}

func lspURIToLocalPath(rawURI string) (string, error) {
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(rawURI)), "file://") {
		return filepath.Clean(rawURI), nil
	}
	u, err := url.Parse(rawURI)
	if err != nil {
		return "", err
	}
	p, err := url.PathUnescape(u.Path)
	if err != nil {
		return "", err
	}
	// Windows file:///C:/... -> C:/...
	if len(p) >= 3 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
	}
	return filepath.FromSlash(p), nil
}

func sha256BytesHex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func lspLineOffset(content string, pos LSPPosition) (int, error) {
	if pos.Line < 0 || pos.Character < 0 {
		return 0, fmt.Errorf("negative LSP position %+v", pos)
	}
	line := 0
	offset := 0
	for i := 0; i < len(content) && line < pos.Line; i++ {
		if content[i] == '\n' {
			line++
			offset = i + 1
		}
	}
	if line < pos.Line {
		if pos.Line == line+1 && pos.Character == 0 {
			return len(content), nil
		}
		return 0, fmt.Errorf("LSP line %d out of bounds (max %d)", pos.Line, line)
	}
	lineEnd := strings.IndexByte(content[offset:], '\n')
	var lineStr string
	if lineEnd < 0 {
		lineStr = content[offset:]
	} else {
		lineStr = content[offset : offset+lineEnd]
	}
	lineStr = strings.TrimSuffix(lineStr, "\r")
	runes := []rune(lineStr)
	col := pos.Character
	if col > len(runes) {
		col = len(runes)
	}
	byteDelta := len(string(runes[:col]))
	return offset + byteDelta, nil
}

func applyTextEditsToContent(content string, edits []LSPTextEdit) (string, error) {
	sorted := append([]LSPTextEdit(nil), edits...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Range.Start.Line != sorted[j].Range.Start.Line {
			return sorted[i].Range.Start.Line > sorted[j].Range.Start.Line
		}
		return sorted[i].Range.Start.Character > sorted[j].Range.Start.Character
	})
	out := content
	for _, ed := range sorted {
		startOff, err := lspLineOffset(out, ed.Range.Start)
		if err != nil {
			return "", err
		}
		endOff, err := lspLineOffset(out, ed.Range.End)
		if err != nil {
			return "", err
		}
		if endOff < startOff || endOff > len(out) {
			return "", fmt.Errorf("invalid edit span [%d:%d]", startOff, endOff)
		}
		out = out[:startOff] + ed.NewText + out[endOff:]
	}
	return out, nil
}

// ApplyLSPWorkspaceEditAtomically applies a multi-file LSP WorkspaceEdit inside workspaceRoot
// with strict path containment, SHA-256 pre-snapshots, and guaranteed all-or-nothing rollback.
func ApplyLSPWorkspaceEditAtomically(workspaceRoot string, edit LSPWorkspaceEdit) (*LSPApplyEditReport, error) {
	root := filepath.Clean(workspaceRoot)
	type fileSnap struct {
		fullPath string
		relPath  string
		existed  bool
		original []byte
	}
	snaps := map[string]*fileSnap{}
	capture := func(fullPath string) (*fileSnap, error) {
		rel, err := filepath.Rel(root, fullPath)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("LSP WorkspaceEdit path %q escapes workspace root %q", fullPath, root)
		}
		cleanFull := filepath.Clean(fullPath)
		if existing, ok := snaps[cleanFull]; ok {
			return existing, nil
		}
		data, readErr := os.ReadFile(cleanFull)
		snap := &fileSnap{
			fullPath: cleanFull,
			relPath:  filepath.ToSlash(rel),
			existed:  readErr == nil,
			original: data,
		}
		snaps[cleanFull] = snap
		return snap, nil
	}
	rollback := func() {
		for _, sp := range snaps {
			if sp.existed {
				_ = os.WriteFile(sp.fullPath, sp.original, 0o600)
			} else {
				_ = os.Remove(sp.fullPath)
			}
		}
	}

	report := &LSPApplyEditReport{
		BeforeSHA256: map[string]string{},
		AfterSHA256:  map[string]string{},
	}

	applyForURI := func(rawURI string, edits []LSPTextEdit) error {
		if len(edits) == 0 {
			return nil
		}
		localPath, err := lspURIToLocalPath(rawURI)
		if err != nil {
			return err
		}
		snap, err := capture(localPath)
		if err != nil {
			return err
		}
		currentBytes, err := os.ReadFile(snap.fullPath)
		if err != nil {
			return err
		}
		if _, ok := report.BeforeSHA256[snap.relPath]; !ok {
			report.BeforeSHA256[snap.relPath] = sha256BytesHex(currentBytes)
		}
		updated, err := applyTextEditsToContent(string(currentBytes), edits)
		if err != nil {
			return fmt.Errorf("apply edit on %s: %w", snap.relPath, err)
		}
		if err := os.WriteFile(snap.fullPath, []byte(updated), 0o600); err != nil {
			return err
		}
		report.AfterSHA256[snap.relPath] = sha256BytesHex([]byte(updated))
		report.TotalEdits += len(edits)
		return nil
	}

	// 1. Apply legacy `changes` map in deterministic URI order
	if len(edit.Changes) > 0 {
		uris := make([]string, 0, len(edit.Changes))
		for u := range edit.Changes {
			uris = append(uris, u)
		}
		sort.Strings(uris)
		for _, u := range uris {
			if err := applyForURI(u, edit.Changes[u]); err != nil {
				rollback()
				return nil, err
			}
		}
	}

	// 2. Apply ordered `documentChanges`
	for _, dc := range edit.DocumentChanges {
		switch strings.ToLower(strings.TrimSpace(dc.Kind)) {
		case "create":
			p, err := lspURIToLocalPath(dc.URI)
			if err != nil {
				rollback()
				return nil, err
			}
			snap, err := capture(p)
			if err != nil {
				rollback()
				return nil, err
			}
			if err := os.MkdirAll(filepath.Dir(snap.fullPath), 0o700); err != nil {
				rollback()
				return nil, err
			}
			if err := os.WriteFile(snap.fullPath, []byte{}, 0o600); err != nil {
				rollback()
				return nil, err
			}
			report.AfterSHA256[snap.relPath] = sha256BytesHex(nil)
		case "rename":
			oldP, err := lspURIToLocalPath(dc.OldURI)
			if err != nil {
				rollback()
				return nil, err
			}
			newP, err := lspURIToLocalPath(dc.NewURI)
			if err != nil {
				rollback()
				return nil, err
			}
			oldSnap, err := capture(oldP)
			if err != nil {
				rollback()
				return nil, err
			}
			newSnap, err := capture(newP)
			if err != nil {
				rollback()
				return nil, err
			}
			if err := os.MkdirAll(filepath.Dir(newSnap.fullPath), 0o700); err != nil {
				rollback()
				return nil, err
			}
			if err := os.Rename(oldSnap.fullPath, newSnap.fullPath); err != nil {
				rollback()
				return nil, err
			}
			report.AfterSHA256[newSnap.relPath] = sha256BytesHex(oldSnap.original)
		case "delete":
			p, err := lspURIToLocalPath(dc.URI)
			if err != nil {
				rollback()
				return nil, err
			}
			snap, err := capture(p)
			if err != nil {
				rollback()
				return nil, err
			}
			if err := os.Remove(snap.fullPath); err != nil && !os.IsNotExist(err) {
				rollback()
				return nil, err
			}
		default:
			if dc.TextDocument != nil {
				if err := applyForURI(dc.TextDocument.URI, dc.Edits); err != nil {
					rollback()
					return nil, err
				}
			}
		}
	}

	for rel := range report.AfterSHA256 {
		report.ModifiedFiles = append(report.ModifiedFiles, rel)
	}
	sort.Strings(report.ModifiedFiles)
	return report, nil
}

// ReSharper-Core Write & Semantic LSP Methods on *lspClient

func (c *lspClient) PrepareRename(ctx context.Context, uri string, line, character int) (json.RawMessage, error) {
	return c.request(ctx, "textDocument/prepareRename", map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"position":     map[string]any{"line": line, "character": character},
	})
}

func (c *lspClient) Rename(ctx context.Context, uri string, line, character int, newName string) (LSPWorkspaceEdit, error) {
	raw, err := c.request(ctx, "textDocument/rename", map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"position":     map[string]any{"line": line, "character": character},
		"newName":      newName,
	})
	if err != nil {
		return LSPWorkspaceEdit{}, err
	}
	var edit LSPWorkspaceEdit
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &edit); err != nil {
			return LSPWorkspaceEdit{}, err
		}
	}
	return edit, nil
}

func (c *lspClient) CodeActions(ctx context.Context, uri string, rng LSPRange) (json.RawMessage, error) {
	return c.request(ctx, "textDocument/codeAction", map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"range":        rng,
		"context":      map[string]any{"diagnostics": []any{}},
	})
}

func (c *lspClient) ResolveCodeAction(ctx context.Context, action json.RawMessage) (json.RawMessage, error) {
	var parsed any
	_ = json.Unmarshal(action, &parsed)
	return c.request(ctx, "codeAction/resolve", parsed)
}

func (c *lspClient) PullDiagnostics(ctx context.Context, uri string) (json.RawMessage, error) {
	return c.request(ctx, "textDocument/diagnostic", map[string]any{
		"textDocument": map[string]any{"uri": uri},
	})
}

func (c *lspClient) WorkspaceDiagnostics(ctx context.Context) (json.RawMessage, error) {
	return c.request(ctx, "workspace/diagnostic", map[string]any{
		"previousResultIds": []any{},
	})
}

func (c *lspClient) PrepareTypeHierarchy(ctx context.Context, uri string, line, character int) (json.RawMessage, error) {
	return c.request(ctx, "textDocument/prepareTypeHierarchy", map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"position":     map[string]any{"line": line, "character": character},
	})
}

func (c *lspClient) TypeHierarchySupertypes(ctx context.Context, item json.RawMessage) (json.RawMessage, error) {
	var parsed any
	_ = json.Unmarshal(item, &parsed)
	return c.request(ctx, "typeHierarchy/supertypes", map[string]any{"item": parsed})
}

func (c *lspClient) TypeHierarchySubtypes(ctx context.Context, item json.RawMessage) (json.RawMessage, error) {
	var parsed any
	_ = json.Unmarshal(item, &parsed)
	return c.request(ctx, "typeHierarchy/subtypes", map[string]any{"item": parsed})
}

func (c *lspClient) InlayHints(ctx context.Context, uri string, rng LSPRange) (json.RawMessage, error) {
	return c.request(ctx, "textDocument/inlayHint", map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"range":        rng,
	})
}

func (c *lspClient) SemanticTokensFull(ctx context.Context, uri string) (json.RawMessage, error) {
	return c.request(ctx, "textDocument/semanticTokens/full", map[string]any{
		"textDocument": map[string]any{"uri": uri},
	})
}

func (c *lspClient) FormatDocument(ctx context.Context, uri string, tabSize int, insertSpaces bool) ([]LSPTextEdit, error) {
	raw, err := c.request(ctx, "textDocument/formatting", map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"options":      map[string]any{"tabSize": tabSize, "insertSpaces": insertSpaces},
	})
	if err != nil {
		return nil, err
	}
	var edits []LSPTextEdit
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &edits); err != nil {
			return nil, err
		}
	}
	return edits, nil
}

func (c *lspClient) FormatRange(ctx context.Context, uri string, rng LSPRange, tabSize int, insertSpaces bool) ([]LSPTextEdit, error) {
	raw, err := c.request(ctx, "textDocument/rangeFormatting", map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"range":        rng,
		"options":      map[string]any{"tabSize": tabSize, "insertSpaces": insertSpaces},
	})
	if err != nil {
		return nil, err
	}
	var edits []LSPTextEdit
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &edits); err != nil {
			return nil, err
		}
	}
	return edits, nil
}
