// SPDX-License-Identifier: Apache-2.0

package main

import "testing"

func TestPhase4PerRepoNOMACodeMemoryTMSDriftAndLearnedInvariants(t *testing.T) {
	repo := t.TempDir()
	mem, err := LoadLocalCodeRepoMemory(repo)
	if err != nil {
		t.Fatal(err)
	}
	h1 := repoMemHash("func Timeout() error { return nil }")
	sym := RepoSymbolEntry{
		SymbolID:  "main::Timeout",
		FilePath:  "src/timeout.go",
		Name:      "Timeout",
		Kind:      "function",
		Signature: "func Timeout() error",
		BodyHash:  h1,
		Language:  "go",
	}
	mem.UpsertSymbolAndPropagateTMS(sym)
	mem.BindCommentOrDoc(sym.SymbolID, "comment", "src/timeout.go:L1 // returns nil on timeout", h1, sym.Signature)

	// Mutate body -> comment becomes STALE
	sym.BodyHash = repoMemHash("func Timeout() error { return ErrDeadlineExceeded }")
	drifted := mem.UpsertSymbolAndPropagateTMS(sym)
	if len(drifted) != 1 || drifted[0].Status != "STALE" {
		t.Fatalf("expected 1 STALE TMS drift alert, got %+v", drifted)
	}

	// Learn invariant from user correction & persist
	mem.LearnInvariantFromCorrection("innerHTML =", "Use dom_safe.js", "Nutze dom_safe.js")
	if err := mem.Save(repo); err != nil {
		t.Fatal(err)
	}

	reloaded, err := LoadLocalCodeRepoMemory(repo)
	if err != nil {
		t.Fatal(err)
	}
	hits := reloaded.CheckInvariants("div.innerHTML = payload;")
	if len(hits) != 1 {
		t.Fatalf("expected 1 invariant violation after reload, got %d", len(hits))
	}
}
