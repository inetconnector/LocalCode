// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// LocalCodeRepoMemory mirrors NOMA's 4-partition per-repo code memory (G_K, G_C, G_D, G_E)
// in `<repo>/.localcode/noma_code_memory.json` so LocalCode works 100% standalone AND interoperably with NOMA.
type LocalCodeRepoMemory struct {
	Version    string                        `json:"version"`
	Symbols    map[string]RepoSymbolEntry    `json:"gk_symbols"`
	Causal     []RepoCausalEdge              `json:"gc_causal_chains"`
	Bindings   map[string]RepoTMSBinding     `json:"gd_tms_bindings"`
	Invariants map[string]RepoInvariantEntry `json:"ge_invariants"`
}

type RepoSymbolEntry struct {
	SymbolID  string `json:"symbol_id"`
	FilePath  string `json:"file_path"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Signature string `json:"signature"`
	BodyHash  string `json:"body_hash"`
	Language  string `json:"language"`
	UpdatedAt int64  `json:"updated_at"`
}

type RepoCausalEdge struct {
	CauseRef  string `json:"cause_ref"`
	EffectRef string `json:"effect_ref"`
	Evidence  string `json:"evidence"`
	CommitSHA string `json:"commit_sha,omitempty"`
}

type RepoTMSBinding struct {
	BindingID      string `json:"binding_id"`
	SourceSymbolID string `json:"source_symbol_id"`
	DependentKind  string `json:"dependent_kind"`
	DependentRef   string `json:"dependent_ref"`
	BoundBodyHash  string `json:"bound_body_hash"`
	BoundSignature string `json:"bound_signature"`
	Status         string `json:"status"` // ACTIVE | STALE
	DriftMessageEN string `json:"drift_message_en,omitempty"`
	DriftMessageDE string `json:"drift_message_de,omitempty"`
	DriftReasonEN  string `json:"drift_reason_en,omitempty"`
	DriftReasonDE  string `json:"drift_reason_de,omitempty"`
}

type RepoInvariantEntry struct {
	RuleID        string `json:"rule_id"`
	Pattern       string `json:"pattern"`
	Severity      string `json:"severity"`
	DescriptionEN string `json:"description_en"`
	DescriptionDE string `json:"description_de"`
	Source        string `json:"source"`
}

func repoMemoryJSONPath(repoRoot string) string {
	return filepath.Join(filepath.Clean(repoRoot), ".localcode", "noma_code_memory.json")
}

func LoadLocalCodeRepoMemory(repoRoot string) (*LocalCodeRepoMemory, error) {
	p := repoMemoryJSONPath(repoRoot)
	mem := &LocalCodeRepoMemory{
		Version:    "noma-repo-memory-v1",
		Symbols:    map[string]RepoSymbolEntry{},
		Bindings:   map[string]RepoTMSBinding{},
		Invariants: map[string]RepoInvariantEntry{},
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return mem, nil
		}
		return nil, err
	}
	if err := json.Unmarshal(raw, mem); err != nil {
		return nil, err
	}
	if mem.Symbols == nil {
		mem.Symbols = map[string]RepoSymbolEntry{}
	}
	if mem.Bindings == nil {
		mem.Bindings = map[string]RepoTMSBinding{}
	}
	if mem.Invariants == nil {
		mem.Invariants = map[string]RepoInvariantEntry{}
	}
	return mem, nil
}

func (m *LocalCodeRepoMemory) Save(repoRoot string) error {
	p := repoMemoryJSONPath(repoRoot)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, data, 0o600)
}

func repoMemHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// UpsertSymbolAndPropagateTMS updates G_K and marks any dependent G_D comments/ADRs/tests STALE on change.
func (m *LocalCodeRepoMemory) UpsertSymbolAndPropagateTMS(sym RepoSymbolEntry) []RepoTMSBinding {
	sym.UpdatedAt = time.Now().Unix()
	m.Symbols[sym.SymbolID] = sym
	var drifted []RepoTMSBinding
	for id, b := range m.Bindings {
		if b.SourceSymbolID != sym.SymbolID {
			continue
		}
		if b.BoundBodyHash != sym.BodyHash || b.BoundSignature != sym.Signature {
			b.Status = "STALE"
			b.DriftMessageEN = fmt.Sprintf("TMS drift: %s '%s' is STALE after change to '%s'.", b.DependentKind, b.DependentRef, sym.SymbolID)
			b.DriftMessageDE = fmt.Sprintf("TMS-Drift: %s '%s' ist VERALTET (STALE) nach Änderung an '%s'.", b.DependentKind, b.DependentRef, sym.SymbolID)
			m.Bindings[id] = b
			drifted = append(drifted, b)
		} else if b.Status == "STALE" {
			b.Status = "ACTIVE"
			b.DriftMessageEN = ""
			b.DriftMessageDE = ""
			m.Bindings[id] = b
		}
	}
	return drifted
}

func (m *LocalCodeRepoMemory) BindCommentOrDoc(symbolID, kind, ref, bodyHash, sig string) RepoTMSBinding {
	id := repoMemHash(symbolID + "|" + kind + "|" + ref)[:16]
	b := RepoTMSBinding{
		BindingID:      id,
		SourceSymbolID: symbolID,
		DependentKind:  kind,
		DependentRef:   ref,
		BoundBodyHash:  bodyHash,
		BoundSignature: sig,
		Status:         "ACTIVE",
	}
	m.Bindings[id] = b
	return b
}

func (m *LocalCodeRepoMemory) LearnInvariantFromCorrection(rejectedSnippet, descEN, descDE string) RepoInvariantEntry {
	id := "learned_" + repoMemHash(strings.TrimSpace(rejectedSnippet))[:12]
	entry := RepoInvariantEntry{
		RuleID:        id,
		Pattern:       strings.TrimSpace(rejectedSnippet),
		Severity:      "block",
		DescriptionEN: descEN,
		DescriptionDE: descDE,
		Source:        "user_correction",
	}
	m.Invariants[id] = entry
	return entry
}

func (m *LocalCodeRepoMemory) CheckInvariants(content string) []RepoInvariantEntry {
	var hits []RepoInvariantEntry
	for _, inv := range m.Invariants {
		if inv.Pattern != "" && strings.Contains(content, inv.Pattern) {
			hits = append(hits, inv)
		}
	}
	return hits
}

// FormatPromptContext renders active learned invariants and stale TMS bindings into a compact prompt section.
func (m *LocalCodeRepoMemory) FormatPromptContext(lang string) string {
	if m == nil || (len(m.Invariants) == 0 && len(m.Bindings) == 0 && len(m.Symbols) == 0) {
		return ""
	}
	var lines []string
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "en") {
		lines = append(lines, "NOMA REPO CODE MEMORY:")
	} else {
		lines = append(lines, "NOMA REPO-CODE-GEDÄCHTNIS:")
	}
	invCount := 0
	for _, inv := range m.Invariants {
		desc := inv.DescriptionDE
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "en") && inv.DescriptionEN != "" {
			desc = inv.DescriptionEN
		}
		if desc == "" {
			desc = inv.Pattern
		}
		lines = append(lines, fmt.Sprintf("- [INVARIANT/%s] %s", inv.Severity, desc))
		invCount++
		if invCount >= 8 {
			break
		}
	}
	staleCount := 0
	for _, b := range m.Bindings {
		if strings.EqualFold(b.Status, "STALE") {
			lines = append(lines, fmt.Sprintf("- [STALE/%s] %s -> %s", b.DependentKind, b.SourceSymbolID, b.DependentRef))
			staleCount++
			if staleCount >= 6 {
				break
			}
		}
	}
	if len(lines) <= 1 {
		return ""
	}
	return strings.Join(lines, "\n")
}
