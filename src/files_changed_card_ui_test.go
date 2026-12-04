// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFilesChangedCardUIMatchesCompactDiffSummaryContract(t *testing.T) {
	for _, rel := range []string{filepath.Join("static", "index.html"), filepath.Join("static", "remote.html")} {
		raw, err := os.ReadFile(rel)
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		text := string(raw)
		requiredTokens := []string{
			"data-summary-card=\"1\"",
			"data-summary-review=\"1\"",
			"files-changed-totals",
			"files-changed-review-btn",
			"file-lang-badge",
			"lang-go",
			"lang-py",
			"lang-js",
			"lang-md",
			"changed-file-stats",
			"stat-add",
			"stat-del",
			"splitMultiFileDiffSections",
			"formatShortDirPath",
			"getFileLangBadge",
			"'apply_patch'",
			"'lsp_rename'",
			"'refactor_apply'",
			"changed-file-accordion",
			"review_changes",
			"collapse_all",
		}
		for _, tok := range requiredTokens {
			if !strings.Contains(text, tok) {
				t.Fatalf("%s missing required files-changed summary token %q", rel, tok)
			}
		}
	}

	// Verify DE/EN parity in i18n_base.js for new keys
	i18nRaw, err := os.ReadFile(filepath.Join("static", "i18n_base.js"))
	if err != nil {
		t.Fatal(err)
	}
	i18n := string(i18nRaw)
	for _, tok := range []string{
		`"files_with_changes":"{count} Dateien geändert"`,
		`"files_with_changes":"{count} files changed"`,
		`"review_changes":"Prüfen"`,
		`"review_changes":"Review"`,
		`"collapse_all":"Zuklappen"`,
		`"collapse_all":"Collapse"`,
	} {
		if !strings.Contains(i18n, tok) {
			t.Fatalf("i18n_base.js missing DE/EN token %s", tok)
		}
	}
}
