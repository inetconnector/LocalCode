// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

var ignoredDirs = map[string]bool{
	".git": true, ".svn": true, ".hg": true,
	"node_modules": true, "vendor": true,
	"bin": true, "obj": true, "dist": true, "build": true, "target": true,
	".idea": true, ".vs": true, ".vscode": false,
	".gradle": true, ".next": true, ".nuxt": true, "coverage": true,
	".localcode": true, ".local" + "codex": true,
}

var ignoredExt = map[string]bool{
	".exe": true, ".dll": true, ".so": true, ".dylib": true,
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".ico": true,
	".zip": true, ".7z": true, ".rar": true, ".tar": true, ".gz": true,
	".pdf": true, ".mp3": true, ".mp4": true, ".mov": true, ".avi": true,
	".woff": true, ".woff2": true, ".ttf": true, ".otf": true,
	".class": true, ".jar": true, ".pyc": true, ".o": true, ".a": true,
}

var errNoObservableProjectChanges = errors.New("no observable project changes")

func noObservableProjectChanges(detail string) error {
	detail = strings.TrimSpace(detail)
	if detail == "" {
		return errNoObservableProjectChanges
	}
	return fmt.Errorf("%w: %s", errNoObservableProjectChanges, detail)
}

func projectTree(root, sub string, maxDepth, maxEntries int) (string, error) {
	if maxDepth <= 0 {
		maxDepth = 3
	}
	if maxDepth > 6 {
		maxDepth = 6
	}
	if maxEntries <= 0 {
		maxEntries = 600
	}
	start, err := ensureWithinRoot(root, sub)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(start)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("not a directory: %s", sub)
	}

	type entry struct {
		rel   string
		isDir bool
	}
	entries := make([]entry, 0, maxEntries)
	baseDepth := strings.Count(filepath.Clean(start), string(filepath.Separator))
	err = filepath.WalkDir(start, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if path == start {
			return nil
		}
		name := d.Name()
		if d.IsDir() && ignoredDirs[name] {
			return filepath.SkipDir
		}
		depth := strings.Count(filepath.Clean(path), string(filepath.Separator)) - baseDepth
		if depth > maxDepth {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		entries = append(entries, entry{filepath.ToSlash(rel), d.IsDir()})
		if len(entries) >= maxEntries {
			return io.EOF
		}
		return nil
	})
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].rel < entries[j].rel })
	var b strings.Builder
	for _, e := range entries {
		if e.isDir {
			b.WriteString("[D] ")
		} else {
			b.WriteString("[F] ")
		}
		b.WriteString(e.rel)
		b.WriteByte('\n')
	}
	if len(entries) >= maxEntries {
		b.WriteString("...[entry limit reached]\n")
	}
	return b.String(), nil
}

func isProbablyText(data []byte) bool {
	if len(data) == 0 {
		return true
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return false
	}
	return utf8.Valid(data)
}

func readProjectFile(root, path string) (string, error) {
	full, err := ensureWithinRoot(root, path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(full)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", fmt.Errorf("path is a directory: %s", path)
	}
	if info.Size() > 1024*1024 {
		return "", fmt.Errorf("file too large (%d bytes): %s", info.Size(), path)
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return "", err
	}
	if !isProbablyText(data) {
		return "", fmt.Errorf("binary or non-UTF-8 file: %s", path)
	}
	return truncateText(string(data), 100000), nil
}

// readProjectFileRange reads a file with exact 1-based line numbers and optional [startLine, endLine] pagination.
func readProjectFileRange(root, path string, startLine, endLine int, withLineNumbers bool) (string, error) {
	full, err := ensureWithinRoot(root, path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(full)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", fmt.Errorf("path is a directory: %s", path)
	}
	if info.Size() > 4*1024*1024 {
		return "", fmt.Errorf("file too large (%d bytes): %s", info.Size(), path)
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return "", err
	}
	if !isProbablyText(data) {
		return "", fmt.Errorf("binary or non-UTF-8 file: %s", path)
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	total := len(lines)
	if startLine <= 0 && endLine <= 0 && !withLineNumbers {
		return truncateText(string(data), 100000), nil
	}
	s := startLine
	if s < 1 {
		s = 1
	}
	e := endLine
	if e <= 0 || e > total {
		e = total
	}
	if s > total {
		return fmt.Sprintf("# %s (total lines: %d; requested start_line=%d beyond EOF)\n", filepath.ToSlash(path), total, s), nil
	}
	if e < s {
		e = s
	}
	// Cap huge single reads to 500 lines when paginated so context stays crisp
	if (startLine > 0 || endLine > 0) && (e-s+1) > 500 {
		e = s + 499
	}
	var out strings.Builder
	fmt.Fprintf(&out, "# %s (lines %d-%d of %d)\n", filepath.ToSlash(path), s, e, total)
	for i := s; i <= e; i++ {
		if withLineNumbers {
			fmt.Fprintf(&out, "%d: %s\n", i, lines[i-1])
		} else {
			out.WriteString(lines[i-1])
			out.WriteByte('\n')
		}
	}
	if e < total {
		fmt.Fprintf(&out, "# ... (%d more lines; call read_file with start_line=%d, end_line=%d)\n", total-e, e+1, min(total, e+250))
	}
	return truncateText(out.String(), 100000), nil
}

func searchProject(root, query, sub string, maxHits int) (string, error) {
	return searchProjectAdvanced(root, query, sub, maxHits, false, "", 0)
}

// searchProjectAdvanced supports regex, file glob filtering, and +/- context lines while skipping binary/ignored dirs.
func searchProjectAdvanced(root, query, sub string, maxHits int, useRegex bool, globFilter string, contextLines int) (string, error) {
	if strings.TrimSpace(query) == "" {
		return "", errors.New("search query is empty")
	}
	if maxHits <= 0 {
		maxHits = 100
	}
	if contextLines < 0 {
		contextLines = 0
	}
	if contextLines > 5 {
		contextLines = 5
	}
	start, err := ensureWithinRoot(root, sub)
	if err != nil {
		return "", err
	}
	var rx *regexp.Regexp
	q := strings.ToLower(query)
	if useRegex {
		rx, err = regexp.Compile("(?i)" + query)
		if err != nil {
			return "", fmt.Errorf("invalid search regex %q: %w", query, err)
		}
	}
	globPattern := strings.TrimSpace(globFilter)
	hits := 0
	var out strings.Builder
	err = filepath.WalkDir(start, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			if path != start && ignoredDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if ignoredExt[strings.ToLower(filepath.Ext(path))] {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		relSlash := filepath.ToSlash(rel)
		if globPattern != "" {
			matchBase, _ := filepath.Match(globPattern, filepath.Base(path))
			matchRel, _ := filepath.Match(globPattern, relSlash)
			if !matchBase && !matchRel {
				return nil
			}
		}
		info, err := d.Info()
		if err != nil || info.Size() > 1024*1024 {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil || !isProbablyText(raw) {
			return nil
		}
		lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
		for idx, line := range lines {
			matched := false
			if rx != nil {
				matched = rx.MatchString(line)
			} else {
				matched = strings.Contains(strings.ToLower(line), q)
			}
			if !matched {
				continue
			}
			lineNo := idx + 1
			if contextLines > 0 {
				lo := idx - contextLines
				if lo < 0 {
					lo = 0
				}
				hi := idx + contextLines
				if hi >= len(lines) {
					hi = len(lines) - 1
				}
				fmt.Fprintf(&out, "%s:%d\n", relSlash, lineNo)
				for j := lo; j <= hi; j++ {
					sep := ":"
					if j == idx {
						sep = ">"
					}
					fmt.Fprintf(&out, "  %d%s %s\n", j+1, sep, truncateText(lines[j], 300))
				}
			} else {
				fmt.Fprintf(&out, "%s:%d: %s\n", relSlash, lineNo, truncateText(strings.TrimSpace(line), 500))
			}
			hits++
			if hits >= maxHits {
				return io.EOF
			}
		}
		return nil
	})
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	if hits == 0 {
		return "No matches.", nil
	}
	if hits >= maxHits {
		out.WriteString("...[hit limit reached]\n")
	}
	return out.String(), nil
}

var genericOutlineDeclRx = regexp.MustCompile(`^\s*(?:export\s+)?(?:pub(?:\([^)]*\))?\s+)?(?:async\s+)?(?:def|class|func|fn|struct|interface|enum|trait|type|function)\s+([A-Za-z0-9_<>()*\s,.:-]{1,100})`)

// outlineProjectFile returns a compact, line-numbered structural symbol outline for fast orientation.
func outlineProjectFile(root, path string) (string, error) {
	full, err := ensureWithinRoot(root, path)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return "", err
	}
	if !isProbablyText(data) {
		return "", fmt.Errorf("binary or non-UTF-8 file: %s", path)
	}
	var out strings.Builder
	fmt.Fprintf(&out, "# Symbol Outline: %s\n", filepath.ToSlash(path))
	if strings.EqualFold(filepath.Ext(full), ".go") {
		fset := token.NewFileSet()
		f, parseErr := parser.ParseFile(fset, full, data, 0)
		if parseErr == nil {
			for _, decl := range f.Decls {
				switch d := decl.(type) {
				case *ast.FuncDecl:
					pos := fset.Position(d.Pos())
					recv := ""
					if d.Recv != nil && len(d.Recv.List) > 0 {
						recv = "(method) "
					}
					fmt.Fprintf(&out, "L%d: func %s%s\n", pos.Line, recv, d.Name.Name)
				case *ast.GenDecl:
					for _, spec := range d.Specs {
						if ts, ok := spec.(*ast.TypeSpec); ok {
							pos := fset.Position(ts.Pos())
							fmt.Fprintf(&out, "L%d: type %s\n", pos.Line, ts.Name.Name)
						}
					}
				}
			}
			return truncateText(out.String(), 24000), nil
		}
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	count := 0
	for idx, ln := range lines {
		if genericOutlineDeclRx.MatchString(ln) {
			fmt.Fprintf(&out, "L%d: %s\n", idx+1, truncateText(strings.TrimSpace(ln), 140))
			count++
			if count >= 250 {
				out.WriteString("...[outline truncated]\n")
				break
			}
		}
	}
	if count == 0 {
		out.WriteString("(no top-level declarations matched)\n")
	}
	return out.String(), nil
}

func backupFile(projectRoot, fullPath string) error {
	info, err := os.Stat(fullPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.IsDir() {
		return errors.New("cannot backup directory")
	}
	data, err := os.ReadFile(fullPath)
	if err != nil {
		return err
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(projectRoot))
	rel, _ := filepath.Rel(projectRoot, fullPath)
	dir := filepath.Join(cache, "LocalCode", "backups", hex.EncodeToString(sum[:8]), time.Now().Format("20060102-150405.000"))
	target := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	return os.WriteFile(target, data, info.Mode().Perm())
}

func replaceText(projectRoot, path, oldText, newText string) (string, error) {
	full, err := ensureWithinRoot(projectRoot, path)
	if err != nil {
		return "", err
	}
	release := acquireEditPathLock(full)
	defer release()

	data, err := os.ReadFile(full)
	if err != nil {
		return "", err
	}
	expected := versionForBytes(data)
	original := string(data)
	count := strings.Count(original, oldText)
	if count != 1 {
		return "", fmt.Errorf("old_text must occur exactly once; found %d occurrences", count)
	}
	updated := strings.Replace(original, oldText, newText, 1)
	if updated == original {
		return "", noObservableProjectChanges("replacement leaves the file unchanged")
	}
	if err := backupFile(projectRoot, full); err != nil {
		return "", err
	}
	info, _ := os.Stat(full)
	mode := os.FileMode(0o644)
	if info != nil {
		mode = info.Mode().Perm()
	}
	if err := atomicWriteFileIfVersion(full, []byte(updated), mode, expected); err != nil {
		return "", err
	}
	return simpleDiff(original, updated), nil
}

func writeProjectFile(projectRoot, path, content string) (string, error) {
	full, err := ensureWithinRoot(projectRoot, path)
	if err != nil {
		return "", err
	}
	release := acquireEditPathLock(full)
	defer release()

	old := ""
	mode := os.FileMode(0o644)
	expected := fileVersion{}
	if data, err := os.ReadFile(full); err == nil {
		if !isProbablyText(data) {
			return "", fmt.Errorf("refusing to overwrite binary or non-UTF-8 file: %s", path)
		}
		old = string(data)
		if old == content {
			return "", noObservableProjectChanges("file already has the requested content")
		}
		expected = versionForBytes(data)
		if info, err := os.Stat(full); err == nil {
			mode = info.Mode().Perm()
		}
		if err := backupFile(projectRoot, full); err != nil {
			return "", err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err := atomicWriteFileIfVersion(full, []byte(content), mode, expected); err != nil {
		return "", err
	}
	return simpleDiff(old, content) + "\n\nPOSTCONDITION:\n" + describePathState("target", full), nil
}

func deleteProjectFile(projectRoot, path string) (string, error) {
	full, err := ensureWithinRoot(projectRoot, path)
	if err != nil {
		return "", err
	}
	release := acquireEditPathLock(full)
	defer release()

	info, err := os.Stat(full)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", errors.New("directory deletion is not allowed")
	}
	old, err := os.ReadFile(full)
	if err != nil {
		return "", err
	}
	expected := versionForBytes(old)
	if err := backupFile(projectRoot, full); err != nil {
		return "", err
	}
	if err := verifyFileVersion(full, expected); err != nil {
		return "", err
	}
	if err := os.Remove(full); err != nil {
		return "", err
	}
	return simpleDiff(string(old), "") + "\n\nPOSTCONDITION:\n" + describePathState("target", full), nil
}

func simpleDiff(oldText, newText string) string {
	oldLines := strings.Split(strings.ReplaceAll(oldText, "\r\n", "\n"), "\n")
	newLines := strings.Split(strings.ReplaceAll(newText, "\r\n", "\n"), "\n")
	// Fast, readable prefix/suffix diff; intentionally bounded for large files.
	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(oldLines)-prefix && suffix < len(newLines)-prefix && oldLines[len(oldLines)-1-suffix] == newLines[len(newLines)-1-suffix] {
		suffix++
	}
	start := prefix
	oldEnd := len(oldLines) - suffix
	newEnd := len(newLines) - suffix
	contextStart := start - 3
	if contextStart < 0 {
		contextStart = 0
	}
	contextOldEnd := oldEnd + 3
	if contextOldEnd > len(oldLines) {
		contextOldEnd = len(oldLines)
	}
	contextNewEnd := newEnd + 3
	if contextNewEnd > len(newLines) {
		contextNewEnd = len(newLines)
	}
	var b strings.Builder
	b.WriteString("--- before\n+++ after\n")
	for i := contextStart; i < start && i < len(oldLines); i++ {
		b.WriteString(" ")
		b.WriteString(oldLines[i])
		b.WriteByte('\n')
	}
	for i := start; i < oldEnd; i++ {
		b.WriteString("-")
		b.WriteString(oldLines[i])
		b.WriteByte('\n')
	}
	for i := start; i < newEnd; i++ {
		b.WriteString("+")
		b.WriteString(newLines[i])
		b.WriteByte('\n')
	}
	tailStartOld := oldEnd
	tailStartNew := newEnd
	tailCount := contextOldEnd - tailStartOld
	if n := contextNewEnd - tailStartNew; n < tailCount {
		tailCount = n
	}
	for i := 0; i < tailCount; i++ {
		b.WriteString(" ")
		b.WriteString(newLines[tailStartNew+i])
		b.WriteByte('\n')
	}
	return truncateText(b.String(), 80000)
}

func executeCommand(parent context.Context, projectRoot, command string, cfg Config) (string, error) {
	timeout := time.Duration(cfg.CommandTimeout) * time.Second
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	if cfg.OSSandboxEnabled || strings.EqualFold(strings.TrimSpace(cfg.SandboxMode), "os") {
		if err := commandBlocked(cfg, command); err != nil {
			return "", err
		}
		policy := DefaultOSSandboxPolicy(projectRoot)
		policy.AllowNetwork = cfg.NetworkEnabled
		policy.AllowedDomains = append([]string(nil), cfg.SandboxAllowedDomains...)
		policy.DeniedDomains = append([]string(nil), cfg.SandboxDeniedDomains...)
		policy.Timeout = timeout
		policy.StripSecrets = true

		res, err := RunSandboxedShell(parent, policy, projectRoot, command, cfg.EnvironmentVars)
		var out strings.Builder
		if strings.TrimSpace(res.Stdout) != "" {
			out.WriteString(strings.TrimRight(res.Stdout, "\r\n"))
			out.WriteByte('\n')
		}
		if strings.TrimSpace(res.Stderr) != "" {
			if out.Len() > 0 {
				out.WriteByte('\n')
			}
			out.WriteString("STDERR:\n")
			out.WriteString(strings.TrimRight(res.Stderr, "\r\n"))
			out.WriteByte('\n')
		}
		fmt.Fprintf(&out, "[sandbox=%s exit=%d audit=%s]", res.SandboxBackend, res.ExitCode, res.AuditDigest)
		if err != nil {
			return truncateText(out.String(), 60000), err
		}
		if res.ExitCode != 0 {
			return truncateText(out.String(), 60000), fmt.Errorf("sandboxed command exited with code %d", res.ExitCode)
		}
		return truncateText(out.String(), 60000), nil
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	return runProjectCommand(ctx, projectRoot, command, cfg)
}
