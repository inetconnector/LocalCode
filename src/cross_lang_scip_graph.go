// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// CrossLangSymbolRef represents a concrete symbol or cross-boundary reference in the SCIP graph.
type CrossLangSymbolRef struct {
	FilePath string `json:"file_path"`
	Language string `json:"language"`
	Symbol   string `json:"symbol"`
	Kind     string `json:"kind"` // definition | ffi_export | ffi_caller | http_endpoint | sql_table
	Line     int    `json:"line"`
}

// CrossLangEdge connects a producer symbol in one language to a consumer in another language.
type CrossLangEdge struct {
	Symbol       string `json:"symbol"`
	FromFile     string `json:"from_file"`
	FromLanguage string `json:"from_language"`
	FromKind     string `json:"from_kind"`
	ToFile       string `json:"to_file"`
	ToLanguage   string `json:"to_language"`
	ToKind       string `json:"to_kind"`
}

// CrossLangSCIPGraph holds the unified polyglot symbol & FFI/API/SQL dependency graph.
type CrossLangSCIPGraph struct {
	RootDir string                          `json:"root_dir"`
	Refs    map[string][]CrossLangSymbolRef `json:"refs"`
	Edges   []CrossLangEdge                 `json:"edges"`
}

// CrossLangRenameResult records an atomic cross-language symbol rename transaction.
type CrossLangRenameResult struct {
	OldSymbol      string            `json:"old_symbol"`
	NewSymbol      string            `json:"new_symbol"`
	UpdatedFiles   []string          `json:"updated_files"`
	LanguagesTouch []string          `json:"languages_touched"`
	Occurrences    int               `json:"occurrences"`
	BeforeSHA256   map[string]string `json:"before_sha256"`
	AfterSHA256    map[string]string `json:"after_sha256"`
}

// BuildCrossLangSCIPGraph indexes a polyglot workspace using Zero-CGO CST parsing
// and connects Rust extern "C" <-> Go LazyDLL/NewProc <-> Python ctypes <-> C# DllImport <-> HTTP/SQL edges.
func BuildCrossLangSCIPGraph(rootDir string) (*CrossLangSCIPGraph, error) {
	root := filepath.Clean(rootDir)
	graph := &CrossLangSCIPGraph{
		RootDir: root,
		Refs:    map[string][]CrossLangSymbolRef{},
	}
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			if p != root && (repoIntelIgnoredDirs[strings.ToLower(d.Name())] || strings.HasPrefix(d.Name(), ".git")) {
				return filepath.SkipDir
			}
			return nil
		}
		lang := normalizeZeroCGOLang(p)
		if lang == "" {
			return nil
		}
		info, statErr := d.Info()
		if statErr != nil || info.Size() > 512*1024 {
			return nil
		}
		raw, readErr := os.ReadFile(p)
		if readErr != nil {
			return nil
		}
		cst, ok := ParseCSTZeroCGO(p, string(raw))
		if !ok {
			return nil
		}
		rel, relErr := filepath.Rel(root, p)
		if relErr != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		for _, sym := range cst.Symbols {
			graph.Refs[sym.Name] = append(graph.Refs[sym.Name], CrossLangSymbolRef{
				FilePath: relSlash,
				Language: lang,
				Symbol:   sym.Name,
				Kind:     "definition",
				Line:     sym.StartLine,
			})
		}
		for _, b := range cst.FFIBoundaries {
			if strings.TrimSpace(b.Symbol) == "" {
				continue
			}
			graph.Refs[b.Symbol] = append(graph.Refs[b.Symbol], CrossLangSymbolRef{
				FilePath: relSlash,
				Language: lang,
				Symbol:   b.Symbol,
				Kind:     b.Kind,
				Line:     b.Line,
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	// Build cross-language edges wherever the same symbol spans 2+ languages (e.g. rust_extern_c -> go_lazyproc)
	for sym, refs := range graph.Refs {
		if len(refs) < 2 {
			continue
		}
		for i := range refs {
			for j := range refs {
				if i == j || refs[i].Language == refs[j].Language {
					continue
				}
				if refs[i].Kind == "rust_extern_c" || refs[i].Kind == "definition" || refs[i].Kind == "sql_table" || refs[i].Kind == "http_endpoint" {
					graph.Edges = append(graph.Edges, CrossLangEdge{
						Symbol:       sym,
						FromFile:     refs[i].FilePath,
						FromLanguage: refs[i].Language,
						FromKind:     refs[i].Kind,
						ToFile:       refs[j].FilePath,
						ToLanguage:   refs[j].Language,
						ToKind:       refs[j].Kind,
					})
				}
			}
		}
	}
	return graph, nil
}

// CrossLanguageAtomicRename renames a symbol across ALL language boundaries in one atomic SHA-256 transaction.
func CrossLanguageAtomicRename(rootDir, oldSymbol, newSymbol string) (*CrossLangRenameResult, error) {
	oldSymbol = strings.TrimSpace(oldSymbol)
	newSymbol = strings.TrimSpace(newSymbol)
	if oldSymbol == "" || newSymbol == "" || oldSymbol == newSymbol {
		return nil, fmt.Errorf("invalid rename pair %q -> %q", oldSymbol, newSymbol)
	}
	identRe := regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	if !identRe.MatchString(oldSymbol) || !identRe.MatchString(newSymbol) {
		return nil, fmt.Errorf("cross-language rename requires valid identifier names: %q -> %q", oldSymbol, newSymbol)
	}

	root := filepath.Clean(rootDir)
	wordRe := regexp.MustCompile(`\b` + regexp.QuoteMeta(oldSymbol) + `\b`)

	type pendingFile struct {
		fullPath string
		relPath  string
		lang     string
		original []byte
		updated  []byte
		hits     int
	}
	var targets []pendingFile

	err := filepath.WalkDir(root, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			if p != root && (repoIntelIgnoredDirs[strings.ToLower(d.Name())] || strings.HasPrefix(d.Name(), ".git")) {
				return filepath.SkipDir
			}
			return nil
		}
		lang := normalizeZeroCGOLang(p)
		if lang == "" {
			return nil
		}
		raw, readErr := os.ReadFile(p)
		if readErr != nil {
			return nil
		}
		matches := wordRe.FindAllIndex(raw, -1)
		if len(matches) == 0 {
			return nil
		}
		updated := wordRe.ReplaceAll(raw, []byte(newSymbol))
		rel, relErr := filepath.Rel(root, p)
		if relErr != nil {
			return nil
		}
		targets = append(targets, pendingFile{
			fullPath: p,
			relPath:  filepath.ToSlash(rel),
			lang:     lang,
			original: raw,
			updated:  updated,
			hits:     len(matches),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(targets) == 0 {
		return nil, fmt.Errorf("symbol %q not found in workspace", oldSymbol)
	}

	res := &CrossLangRenameResult{
		OldSymbol:    oldSymbol,
		NewSymbol:    newSymbol,
		BeforeSHA256: map[string]string{},
		AfterSHA256:  map[string]string{},
	}
	langSet := map[string]bool{}
	written := 0
	for _, tf := range targets {
		res.BeforeSHA256[tf.relPath] = sha256BytesHex(tf.original)
		if err := os.WriteFile(tf.fullPath, tf.updated, 0o600); err != nil {
			// Rollback all previously written files atomically
			for i := 0; i < written; i++ {
				_ = os.WriteFile(targets[i].fullPath, targets[i].original, 0o600)
			}
			return nil, fmt.Errorf("atomic cross-language rename rolled back: %w", err)
		}
		written++
		res.AfterSHA256[tf.relPath] = sha256BytesHex(tf.updated)
		res.UpdatedFiles = append(res.UpdatedFiles, tf.relPath)
		res.Occurrences += tf.hits
		langSet[tf.lang] = true
	}
	sort.Strings(res.UpdatedFiles)
	for l := range langSet {
		res.LanguagesTouch = append(res.LanguagesTouch, l)
	}
	sort.Strings(res.LanguagesTouch)
	return res, nil
}
