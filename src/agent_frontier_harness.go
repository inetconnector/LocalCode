// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// WorkspacePlanStep tracks structured multi-step progress in .localcode/plan.json.
type WorkspacePlanStep struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"` // "pending" | "in_progress" | "done" | "failed"
	Notes  string `json:"notes,omitempty"`
}

type WorkspacePlan struct {
	TaskSummary      string              `json:"task_summary"`
	RuntimeTarget    string              `json:"runtime_target"` // e.g. "browser_web" | "node_cli" | "python" | "go"
	EntryPoint       string              `json:"entry_point,omitempty"`
	ArchitectureNote string              `json:"architecture_note,omitempty"`
	UpdatedAt        string              `json:"updated_at"`
	Steps            []WorkspacePlanStep `json:"steps"`
	OpenDefects      []string            `json:"open_defects,omitempty"`
}

type CodeQualityDefect struct {
	Severity string `json:"severity"` // "BLOCKER" | "WARNING"
	Code     string `json:"code"`
	Path     string `json:"path"`
	Message  string `json:"message"`
}

func workspacePlanPath(project string) string {
	return filepath.Join(project, ".localcode", "plan.json")
}

func loadWorkspacePlan(project string) *WorkspacePlan {
	if strings.TrimSpace(project) == "" {
		return nil
	}
	data, err := os.ReadFile(workspacePlanPath(project))
	if err != nil {
		return nil
	}
	var p WorkspacePlan
	if json.Unmarshal(data, &p) != nil {
		return nil
	}
	return &p
}

func saveWorkspacePlan(project string, plan WorkspacePlan) error {
	if strings.TrimSpace(project) == "" {
		return nil
	}
	plan.UpdatedAt = time.Now().Format(time.RFC3339)
	target := workspacePlanPath(project)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(plan, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(target, append(raw, '\n'), 0o644)
}

func markWorkspacePlanStepForPath(project, relOrID, status string) {
	plan := loadWorkspacePlan(project)
	if plan == nil || len(plan.Steps) == 0 {
		return
	}
	needle := strings.ToLower(filepath.ToSlash(strings.TrimSpace(relOrID)))
	changed := false
	for i := range plan.Steps {
		if strings.EqualFold(plan.Steps[i].ID, needle) || strings.HasPrefix(strings.ToLower(plan.Steps[i].Title), needle+" ") || strings.EqualFold(plan.Steps[i].Title, needle) {
			if plan.Steps[i].Status != status {
				plan.Steps[i].Status = status
				changed = true
			}
		}
	}
	if changed {
		_ = saveWorkspacePlan(project, *plan)
	}
}

var (
	reSymbolJS   = regexp.MustCompile(`(?m)^(?:export\s+)?(?:async\s+)?(?:function\s+([A-Za-z0-9_$]+)|class\s+([A-Za-z0-9_$]+)|(?:const|let|var)\s+([A-Za-z0-9_$]+)\s*=\s*(?:async\s*)?(?:\([^)]*\)\s*=>|function))`)
	reSymbolPy   = regexp.MustCompile(`(?m)^(?:async\s+def|def|class)\s+([A-Za-z0-9_]+)`)
	reSymbolGo   = regexp.MustCompile(`(?m)^func\s+(?:\([^)]+\)\s+)?([A-Za-z0-9_]+)\(`)
	reHTMLScript = regexp.MustCompile(`(?i)<script\b[^>]*\bsrc\s*=\s*["']([^"']+)["'][^>]*>`)
	reHTMLLink   = regexp.MustCompile(`(?i)<link\b[^>]*\bhref\s*=\s*["']([^"']+)["'][^>]*>`)
	reStubLine   = regexp.MustCompile(`(?i)(//\s*(todo|fixme|placeholder|stub|implement\b|add assertions|initialize\b.*here|.*logic here|beispiel\s*:|example\s*:|minimal\s*mockup)|#\s*(todo|fixme|placeholder|stub)|throw\s+new\s+Error\s*\(\s*["']not implemented|raise\s+NotImplementedError)`)
	reBrowserBad = regexp.MustCompile(`(?m)(\bglobal\.[A-Za-z_$]|\brequire\s*\(\s*['"]|\bmodule\.exports\b|\bexports\.[A-Za-z_$])`)
	reTestBlock  = regexp.MustCompile(`(?s)\b(?:it|test)\s*\(\s*['"][^'"]+['"]\s*,\s*(?:async\s*)?\([^)]*\)\s*=>\s*\{([^}]*)\}`)
	reAssertion  = regexp.MustCompile(`\b(assert|expect|strictEqual|deepStrictEqual|equal|notEqual|ok|throws|match|t\.Fatal|t\.Error|pytest\.raises)\b`)
)

// buildLiveWorkspaceRepoMap produces a concise, deterministic symbol & structure snapshot of the workspace.
func buildLiveWorkspaceRepoMap(project string) string {
	if strings.TrimSpace(project) == "" {
		return ""
	}
	skipDirs := map[string]bool{".git": true, "node_modules": true, "__pycache__": true, ".venv": true, "build": true, "dist": true, ".localcode": true}
	var entries []string
	_ = filepath.WalkDir(project, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || path == project {
			return nil
		}
		if d.IsDir() {
			if skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if len(entries) >= 60 {
			return filepath.SkipAll
		}
		rel, err := filepath.Rel(project, path)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if rel == "STATE.md" || rel == "AGENTS.md" {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > 256<<10 {
			entries = append(entries, fmt.Sprintf("- %s (%d bytes)", rel, info.Size()))
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		text := string(raw)
		lineCount := strings.Count(text, "\n") + 1
		ext := strings.ToLower(filepath.Ext(rel))
		syms := extractFileSymbols(ext, text)
		if len(syms) > 0 {
			if len(syms) > 12 {
				syms = append(syms[:12], fmt.Sprintf("(+%d more)", len(syms)-12))
			}
			entries = append(entries, fmt.Sprintf("- %s (%d lines) :: %s", rel, lineCount, strings.Join(syms, ", ")))
		} else {
			entries = append(entries, fmt.Sprintf("- %s (%d lines)", rel, lineCount))
		}
		return nil
	})
	sort.Strings(entries)
	var b strings.Builder
	b.WriteString("LIVE WORKSPACE REPO-MAP:\n")
	if len(entries) == 0 {
		b.WriteString("- (empty workspace)\n")
	} else {
		for _, e := range entries {
			b.WriteString(e)
			b.WriteByte('\n')
		}
	}
	if plan := loadWorkspacePlan(project); plan != nil && len(plan.Steps) > 0 {
		b.WriteString("\nACTIVE WORKSPACE PLAN:\n")
		for _, st := range plan.Steps {
			b.WriteString(fmt.Sprintf("- [%s] %s", strings.ToUpper(st.Status), st.Title))
			if st.Notes != "" {
				b.WriteString(" (" + st.Notes + ")")
			}
			b.WriteByte('\n')
		}
		if len(plan.OpenDefects) > 0 {
			b.WriteString("OPEN DEFECTS:\n")
			for _, d := range plan.OpenDefects {
				b.WriteString("- " + d + "\n")
			}
		}
	}
	return b.String()
}

func extractFileSymbols(ext, text string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	switch ext {
	case ".js", ".mjs", ".cjs", ".ts", ".tsx":
		for _, m := range reSymbolJS.FindAllStringSubmatch(text, 30) {
			for i := 1; i < len(m); i++ {
				if m[i] != "" {
					add(m[i])
					break
				}
			}
		}
	case ".py":
		for _, m := range reSymbolPy.FindAllStringSubmatch(text, 30) {
			if len(m) > 1 {
				add(m[1])
			}
		}
	case ".go":
		for _, m := range reSymbolGo.FindAllStringSubmatch(text, 30) {
			if len(m) > 1 {
				add(m[1])
			}
		}
	case ".html", ".htm":
		for _, m := range reHTMLScript.FindAllStringSubmatch(text, 20) {
			if len(m) > 1 {
				add("script:" + m[1])
			}
		}
	}
	return out
}

func workspaceHasBundler(project string) bool {
	raw, err := os.ReadFile(filepath.Join(project, "package.json"))
	if err != nil {
		return false
	}
	low := strings.ToLower(string(raw))
	return strings.Contains(low, `"vite"`) || strings.Contains(low, `"webpack"`) || strings.Contains(low, `"esbuild"`) || strings.Contains(low, `"parcel"`) || strings.Contains(low, `"rollup"`)
}

// collectHTMLScriptTargets scans workspace HTML files and returns the set of relative JS paths loaded by browsers.
func collectHTMLScriptTargets(project string) map[string]bool {
	targets := map[string]bool{}
	entries, err := os.ReadDir(project)
	if err != nil {
		return targets
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if ext != ".html" && ext != ".htm" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(project, e.Name()))
		if err != nil {
			continue
		}
		for _, m := range reHTMLScript.FindAllStringSubmatch(string(raw), 40) {
			if len(m) < 2 {
				continue
			}
			src := strings.TrimSpace(m[1])
			if strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://") || strings.HasPrefix(src, "//") {
				continue
			}
			src = strings.SplitN(src, "?", 2)[0]
			targets[filepath.ToSlash(filepath.Clean(src))] = true
		}
	}
	return targets
}

// validateFileBeforeOrAfterWrite enforces generic zero-stub, module-contract, and syntax quality gates.
func validateFileQuality(project, relPath, content string) []CodeQualityDefect {
	defects := []CodeQualityDefect{}
	normRel := filepath.ToSlash(filepath.Clean(strings.TrimSpace(relPath)))
	ext := strings.ToLower(filepath.Ext(normRel))
	lowName := strings.ToLower(filepath.Base(normRel))

	// Skip non-code markdown/text files
	if ext == ".md" || ext == ".txt" || ext == ".json" || ext == ".css" || ext == ".svg" {
		return defects
	}

	// 1. Generic Stub / Placeholder detection
	for lineNo, line := range strings.Split(content, "\n") {
		if reStubLine.MatchString(line) {
			defects = append(defects, CodeQualityDefect{
				Severity: "BLOCKER",
				Code:     "STUB_PLACEHOLDER",
				Path:     normRel,
				Message:  fmt.Sprintf("Line %d contains an unimplemented stub/placeholder (%q). Write the complete real implementation instead.", lineNo+1, strings.TrimSpace(line)),
			})
			if len(defects) >= 3 {
				break
			}
		}
	}

	// 2. Empty test blocks without assertions in JS/TS test files
	if (ext == ".js" || ext == ".mjs" || ext == ".ts") && (strings.Contains(lowName, "test") || strings.Contains(lowName, "spec")) {
		for _, m := range reTestBlock.FindAllStringSubmatch(content, 20) {
			if len(m) > 1 && !reAssertion.MatchString(m[1]) {
				defects = append(defects, CodeQualityDefect{
					Severity: "BLOCKER",
					Code:     "EMPTY_TEST_ASSERTION",
					Path:     normRel,
					Message:  "Test block contains no real assertion (assert/expect). Every test must assert concrete behavior.",
				})
				break
			}
		}
	}

	// 3. Browser-vs-Node Module Contract check (prevents ReferenceError: global/require is not defined in browser!)
	if (ext == ".js" || ext == ".mjs") && !strings.Contains(lowName, "test") && !strings.Contains(lowName, "spec") && !workspaceHasBundler(project) {
		htmlTargets := collectHTMLScriptTargets(project)
		_, hasIndexHTML := os.Stat(filepath.Join(project, "index.html"))
		isBrowserScript := htmlTargets[normRel] || (hasIndexHTML == nil && strings.Contains(content, "document.")) || (hasIndexHTML == nil && strings.Contains(content, "requestAnimationFrame"))
		if isBrowserScript {
			// Guarded CJS export (`if (typeof module !== 'undefined') module.exports = ...`) is safe in browser;
			// unguarded global./require(/module.exports at top-level crashes every browser!
			filtered := stripGuardedModuleExports(content)
			if m := reBrowserBad.FindString(filtered); m != "" {
				defects = append(defects, CodeQualityDefect{
					Severity: "BLOCKER",
					Code:     "BROWSER_NODE_MISMATCH",
					Path:     normRel,
					Message:  fmt.Sprintf("Browser script uses Node-only symbol %q without a bundler, which causes ReferenceError in browsers. Use standard browser globals/ES modules (`<script type=\"module\">`) or guard optional exports with `if (typeof module !== 'undefined' && module.exports)`.", strings.TrimSpace(m)),
				})
			}
		}
	}

	// 4. HTML missing local <script src> or <link href> targets
	if ext == ".html" || ext == ".htm" {
		for _, m := range reHTMLScript.FindAllStringSubmatch(content, 30) {
			if len(m) < 2 {
				continue
			}
			src := strings.SplitN(strings.TrimSpace(m[1]), "?", 2)[0]
			if src == "" || strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://") || strings.HasPrefix(src, "//") || strings.HasPrefix(src, "data:") {
				continue
			}
			if _, err := os.Stat(filepath.Join(project, filepath.FromSlash(src))); err != nil {
				defects = append(defects, CodeQualityDefect{
					Severity: "WARNING",
					Code:     "MISSING_SCRIPT_TARGET",
					Path:     normRel,
					Message:  fmt.Sprintf("HTML references local script %q which does not exist yet.", src),
				})
			}
		}
	}

	// 5. Fast language syntax verification (node --check / python -m py_compile)
	if project != "" {
		absFile := filepath.Join(project, filepath.FromSlash(normRel))
		if _, err := os.Stat(absFile); err == nil {
			if (ext == ".js" || ext == ".mjs") && commandExistsOnPath("node") {
				ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
				cmd := exec.CommandContext(ctx, "node", "--check", absFile)
				hideCommandWindow(cmd)
				var stderr bytes.Buffer
				cmd.Stderr = &stderr
				if runErr := cmd.Run(); runErr != nil {
					defects = append(defects, CodeQualityDefect{
						Severity: "BLOCKER",
						Code:     "JS_SYNTAX_ERROR",
						Path:     normRel,
						Message:  "JavaScript syntax error: " + truncateText(strings.TrimSpace(stderr.String()), 500),
					})
				}
				cancel()
			} else if ext == ".py" && commandExistsOnPath("python") {
				ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
				cmd := exec.CommandContext(ctx, "python", "-m", "py_compile", absFile)
				hideCommandWindow(cmd)
				var stderr bytes.Buffer
				cmd.Stderr = &stderr
				if runErr := cmd.Run(); runErr != nil {
					defects = append(defects, CodeQualityDefect{
						Severity: "BLOCKER",
						Code:     "PY_SYNTAX_ERROR",
						Path:     normRel,
						Message:  "Python syntax error: " + truncateText(strings.TrimSpace(stderr.String()), 500),
					})
				}
				cancel()
			}
		}
	}

	return defects
}

var (
	reGuardedCJS        = regexp.MustCompile(`(?s)if\s*\(\s*typeof\s+module\s*!==?\s*['"]undefined['"][^)]*\)\s*\{[^}]*\}`)
	reGuardedCJSTernary = regexp.MustCompile(`\(\s*typeof\s+module\s*!==?\s*['"]undefined['"][^)]*\)\s*\?\s*require\s*\([^)]*\)\s*:`)
	reTopLevelLetConst  = regexp.MustCompile(`(?m)^(?:let|const|class)\s+([A-Za-z_$][A-Za-z0-9_$]*)\b`)
	reHTMLClassicScript = regexp.MustCompile(`(?i)<script\b([^>]*)src\s*=\s*["']([^"']+)["'][^>]*>`)
)

func stripGuardedModuleExports(src string) string {
	s := reGuardedCJS.ReplaceAllString(src, "")
	s = reGuardedCJSTernary.ReplaceAllString(s, "window.")
	return s
}

// validateWorkspaceBeforeFinish audits the whole project for unresolved stubs, syntax errors, and broken browser references.
func validateWorkspaceBeforeFinish(project string) []CodeQualityDefect {
	all := []CodeQualityDefect{}
	skipDirs := map[string]bool{".git": true, "node_modules": true, "__pycache__": true, ".venv": true, "build": true, "dist": true, ".localcode": true}
	_ = filepath.WalkDir(project, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || path == project {
			return nil
		}
		if d.IsDir() {
			if skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(project, path)
		if err != nil {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > 256<<10 {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		defs := validateFileQuality(project, rel, string(raw))
		all = append(all, defs...)
		return nil
	})

	// Cross-script global let/const/class collision check for classic <script src> tags in index.html
	if idxBytes, err := os.ReadFile(filepath.Join(project, "index.html")); err == nil {
		declaredBy := map[string]string{}
		for _, m := range reHTMLClassicScript.FindAllStringSubmatch(string(idxBytes), 30) {
			if len(m) < 3 {
				continue
			}
			attrs := strings.ToLower(m[1])
			if strings.Contains(attrs, `type="module"`) || strings.Contains(attrs, `type='module'`) {
				continue
			}
			src := strings.SplitN(strings.TrimSpace(m[2]), "?", 2)[0]
			if src == "" || strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://") || strings.HasPrefix(src, "//") {
				continue
			}
			rawJS, rErr := os.ReadFile(filepath.Join(project, filepath.FromSlash(src)))
			if rErr != nil {
				continue
			}
			for _, dm := range reTopLevelLetConst.FindAllStringSubmatch(string(rawJS), 120) {
				if len(dm) < 2 {
					continue
				}
				ident := dm[1]
				if prevFile, exists := declaredBy[ident]; exists && prevFile != src {
					all = append(all, CodeQualityDefect{
						Severity: "BLOCKER",
						Code:     "BROWSER_GLOBAL_REDECLARATION",
						Path:     src,
						Message:  fmt.Sprintf("Identifier %q is declared at top-level in both %q and %q loaded as classic <script> tags, causing a browser SyntaxError. Wrap each file in an IIFE/namespace or use ES modules.", ident, prevFile, src),
					})
				} else {
					declaredBy[ident] = src
				}
			}
		}
	}
	return all
}

// frontierSelfDesignGuidance returns 100% generic engineering instructions that work across all software domains.
func frontierSelfDesignGuidance() string {
	return strings.Join([]string{
		"GENERIC FRONTIER ENGINEERING PROTOCOL (APPLIES TO EVERY SOFTWARE PROJECT):",
		"1. SELF-DESIGN FIRST & NO DOC THRASHING: In an empty or greenfield project, derive a complete, cohesive architecture from the user's request and write the real executable source files immediately. Do NOT waste steps creating or rewriting README.md / STATE.md while application code or tests are unfinished.",
		"2. SINGLE COHESIVE ARCHITECTURE: Never create duplicate or orphaned entry files, never start conflicting multiple render loops across files, and never redeclare the same top-level `let`/`const`/`class` name across multiple classic `<script src>` files (wrap modules cleanly in IIFEs/namespaces or use `<script type=\"module\">`).",
		"3. RUNTIME CONTRACT DISCIPLINE: For browser web apps without a bundler, NEVER use unguarded Node-only `global.`, `require()`, or `module.exports`. Use clean browser globals/ES modules or dual-safe guards (`if (typeof module !== 'undefined' && module.exports)`) so `index.html` runs directly in any browser with zero console errors AND supports `node --test` on DOM-free core logic.",
		"4. RESPONSIVE & COMPLETE IMPLEMENTATION: Never stop at a minimal toy skeleton or placeholder box. Fully implement every requested feature, state transition, control scheme (desktop + touch buttons if mobile-friendly), visual HUD/feedback, and responsive CSS (`max-width: 100%`).",
		"5. ZERO STUBS & REAL RUNTIME VERIFICATION BEFORE FINISH: Never leave `// ... logic here`, `// TODO`, or empty test bodies without real assertions. Run real tests and verify the rendered app before calling `finish`.",
	}, "\n")
}
