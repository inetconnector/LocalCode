// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	remotePreviewTicketTTL = 30 * time.Minute
	remoteMaxFileReadBytes = 512 << 10
	remoteMaxFileSaveBytes = 512 << 10
)

type remotePreviewTicket struct {
	Project   string
	ExpiresAt time.Time
}

var (
	remotePreviewTicketsMu sync.Mutex
	remotePreviewTickets   = map[string]remotePreviewTicket{}
)

type ProjectRunnerOption struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"` // "preview" | "command" | "verify" | "prompt"
	LabelDE     string `json:"label_de"`
	LabelEN     string `json:"label_en"`
	Description string `json:"description,omitempty"`
	Entry       string `json:"entry,omitempty"`
	Command     string `json:"command,omitempty"`
}

func registerCodexWorkspaceRemoteRoutes(remote *RemoteServer) {
	remote.mux.HandleFunc("/remote/api/project-runners", remote.withAuth(remote.handleRemoteProjectRunners))
	remote.mux.HandleFunc("/remote/api/preview-ticket", remote.withAuth(remote.handleRemotePreviewTicket))
	remote.mux.HandleFunc("/remote/preview/", remote.handleRemoteWorkspacePreview)
	remote.mux.HandleFunc("/remote/api/files", remote.withAuth(remote.handleRemoteFilesList))
	remote.mux.HandleFunc("/remote/api/file-content", remote.withAuth(remote.handleRemoteFileContent))
	remote.mux.HandleFunc("/remote/api/file-save", remote.withAuth(remote.handleRemoteFileSave))
	remote.mux.HandleFunc("/remote/api/git-summary", remote.withAuth(remote.handleRemoteGitSummary))
	remote.mux.HandleFunc("/remote/api/git-action", remote.withAuth(remote.handleRemoteGitAction))
	remote.mux.HandleFunc("/remote/api/pty", remote.withAuth(remote.handleRemotePTY))
	remote.mux.HandleFunc("/remote/api/verify-runtime", remote.withAuth(remote.handleRemoteVerifyRuntime))
	remote.mux.HandleFunc("/remote/api/plan", remote.withAuth(remote.handleRemoteWorkspacePlan))
	remote.mux.HandleFunc("/remote/api/ecosystem-status", remote.withAuth(remote.handleRemoteEcosystemStatus))
}

func (s *RemoteServer) resolveAuthorizedProject(rawProject string) (string, error) {
	project := strings.TrimSpace(rawProject)
	if project == "" {
		s.state.mu.RLock()
		project = strings.TrimSpace(s.state.Config.LastProject)
		s.state.mu.RUnlock()
	}
	if project == "" {
		return "", fmt.Errorf("no project selected")
	}
	abs, err := filepath.Abs(project)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(abs)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("project directory does not exist")
	}
	return abs, nil
}

func resolveContainedWorkspacePath(projectRoot, relPath string) (string, error) {
	cleanRel := filepath.Clean(strings.TrimSpace(relPath))
	if cleanRel == "." || cleanRel == "" {
		return projectRoot, nil
	}
	if filepath.IsAbs(cleanRel) || strings.HasPrefix(cleanRel, "..") {
		return "", fmt.Errorf("path escapes workspace")
	}
	full := filepath.Join(projectRoot, cleanRel)
	absFull, err := filepath.Abs(full)
	if err != nil {
		return "", err
	}
	absRoot, err := filepath.Abs(projectRoot)
	if err != nil {
		return "", err
	}
	relCheck, err := filepath.Rel(absRoot, absFull)
	if err != nil || strings.HasPrefix(relCheck, "..") || filepath.IsAbs(relCheck) {
		return "", fmt.Errorf("path escapes workspace")
	}
	return absFull, nil
}

// discoverGenericProjectRunners inspects workspace files dynamically without domain hardcodes.
func discoverGenericProjectRunners(projectRoot string) []ProjectRunnerOption {
	runners := []ProjectRunnerOption{}

	// 1. Static web entrypoints (index.html, public/index.html, dist/index.html)
	for _, cand := range []string{"index.html", filepath.Join("public", "index.html"), filepath.Join("dist", "index.html")} {
		if info, err := os.Stat(filepath.Join(projectRoot, cand)); err == nil && !info.IsDir() {
			rel := filepath.ToSlash(cand)
			runners = append(runners, ProjectRunnerOption{
				ID:          "web_preview",
				Kind:        "preview",
				LabelDE:     "Live-Vorschau öffnen",
				LabelEN:     "Open Live Preview",
				Description: rel,
				Entry:       rel,
			})
			runners = append(runners, ProjectRunnerOption{
				ID:          "verify_web_runtime",
				Kind:        "verify",
				LabelDE:     "Browser- & Laufzeit-Check",
				LabelEN:     "Browser & Runtime Check",
				Description: rel,
				Entry:       rel,
			})
			break
		}
	}

	// 2. package.json scripts
	if raw, err := os.ReadFile(filepath.Join(projectRoot, "package.json")); err == nil {
		var pkg struct {
			Scripts map[string]string `json:"scripts"`
		}
		if json.Unmarshal(raw, &pkg) == nil && len(pkg.Scripts) > 0 {
			for _, sc := range []string{"test", "build", "lint"} {
				if _, ok := pkg.Scripts[sc]; ok {
					runners = append(runners, ProjectRunnerOption{
						ID:          "npm_" + sc,
						Kind:        "command",
						LabelDE:     "npm run " + sc,
						LabelEN:     "npm run " + sc,
						Description: pkg.Scripts[sc],
						Command:     "npm run " + sc,
					})
				}
			}
		}
	}

	// 3. Built-in Node tests (*test*.js) without package.json
	if entries, err := os.ReadDir(projectRoot); err == nil {
		for _, e := range entries {
			low := strings.ToLower(e.Name())
			if !e.IsDir() && strings.HasSuffix(low, ".js") && strings.Contains(low, "test") {
				runners = append(runners, ProjectRunnerOption{
					ID:          "node_test",
					Kind:        "command",
					LabelDE:     "Node-Tests ausführen",
					LabelEN:     "Run Node Tests",
					Description: "node --test",
					Command:     "node --test",
				})
				break
			}
		}
	}

	// 4. Python project
	if _, err := os.Stat(filepath.Join(projectRoot, "pyproject.toml")); err == nil {
		runners = append(runners, ProjectRunnerOption{
			ID:          "pytest",
			Kind:        "command",
			LabelDE:     "Pytest ausführen",
			LabelEN:     "Run Pytest",
			Description: "pytest -q",
			Command:     "pytest -q",
		})
	}

	// 5. Go project
	if _, err := os.Stat(filepath.Join(projectRoot, "go.mod")); err == nil {
		runners = append(runners, ProjectRunnerOption{
			ID:          "go_test",
			Kind:        "command",
			LabelDE:     "Go-Tests ausführen",
			LabelEN:     "Run Go Tests",
			Description: "go test ./...",
			Command:     "go test ./...",
		})
	}

	// 6. Rust project
	if _, err := os.Stat(filepath.Join(projectRoot, "Cargo.toml")); err == nil {
		runners = append(runners, ProjectRunnerOption{
			ID:          "cargo_test",
			Kind:        "command",
			LabelDE:     "Cargo-Tests ausführen",
			LabelEN:     "Run Cargo Tests",
			Description: "cargo test",
			Command:     "cargo test",
		})
	}

	// 7. Android project ONLY when AndroidManifest.xml or gradlew exists in the workspace
	hasAndroid := false
	for _, marker := range []string{"AndroidManifest.xml", filepath.Join("app", "src", "main", "AndroidManifest.xml"), "gradlew.bat", "gradlew"} {
		if _, err := os.Stat(filepath.Join(projectRoot, marker)); err == nil {
			hasAndroid = true
			break
		}
	}
	if hasAndroid {
		runners = append(runners, ProjectRunnerOption{
			ID:          "android_build",
			Kind:        "command",
			LabelDE:     "Android-Build prüfen",
			LabelEN:     "Verify Android Build",
			Description: "Android project detected",
			Command:     "gradlew.bat assembleDebug",
		})
	}

	return runners
}

func (s *RemoteServer) handleRemoteProjectRunners(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	project, err := s.resolveAuthorizedProject(r.URL.Query().Get("project"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	runners := discoverGenericProjectRunners(project)
	w.Header().Set("Content-Type", "application/json")
	_ = writeJSON(w, map[string]any{
		"project": project,
		"runners": runners,
	})
}

func issueRemotePreviewTicket(project string) string {
	buf := make([]byte, 24)
	_, _ = rand.Read(buf)
	tok := hex.EncodeToString(buf)
	now := time.Now()
	remotePreviewTicketsMu.Lock()
	for k, v := range remotePreviewTickets {
		if now.After(v.ExpiresAt) {
			delete(remotePreviewTickets, k)
		}
	}
	remotePreviewTickets[tok] = remotePreviewTicket{
		Project:   project,
		ExpiresAt: now.Add(remotePreviewTicketTTL),
	}
	remotePreviewTicketsMu.Unlock()
	return tok
}

func lookupRemotePreviewTicket(tok string) (string, bool) {
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return "", false
	}
	remotePreviewTicketsMu.Lock()
	defer remotePreviewTicketsMu.Unlock()
	entry, ok := remotePreviewTickets[tok]
	if !ok || time.Now().After(entry.ExpiresAt) {
		delete(remotePreviewTickets, tok)
		return "", false
	}
	return entry.Project, true
}

func (s *RemoteServer) handleRemotePreviewTicket(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Project string `json:"project"`
		Entry   string `json:"entry"`
	}
	_ = readJSON(io.LimitReader(r.Body, 4096), &req)
	project, err := s.resolveAuthorizedProject(req.Project)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	entry := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(req.Entry)), "/")
	if entry == "" {
		entry = "index.html"
	}
	ticket := issueRemotePreviewTicket(project)
	w.Header().Set("Content-Type", "application/json")
	_ = writeJSON(w, map[string]any{
		"ticket": ticket,
		"url":    fmt.Sprintf("/remote/preview/%s/%s", ticket, entry),
		"entry":  entry,
	})
}

const previewConsoleBridgeSnippet = `<script>(function(){if(window.__lcPreviewBridge)return;window.__lcPreviewBridge=true;function emit(kind,msg){try{window.parent&&window.parent.postMessage({type:'lc_preview_log',kind:kind,message:String(msg||'')},'*');}catch(_){}}window.addEventListener('error',function(e){emit('error',(e.message||'Error')+(e.filename?' ('+e.filename+':'+e.lineno+')':''));});window.addEventListener('unhandledrejection',function(e){emit('error','UnhandledPromise: '+(e.reason&&e.reason.message?e.reason.message:String(e.reason||'')));});var origErr=console.error;console.error=function(){emit('error',Array.prototype.slice.call(arguments).map(String).join(' '));return origErr.apply(console,arguments);};})();</script>`

// handleRemoteWorkspacePreview serves workspace static assets cleanly inside the same-origin mobile preview iframe.
func (s *RemoteServer) handleRemoteWorkspacePreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/remote/preview/")
	parts := strings.SplitN(rest, "/", 2)
	if len(parts) == 0 || strings.TrimSpace(parts[0]) == "" {
		http.Error(w, "missing preview ticket", http.StatusUnauthorized)
		return
	}
	projectRoot, ok := lookupRemotePreviewTicket(parts[0])
	if !ok {
		http.Error(w, "expired or invalid preview ticket", http.StatusUnauthorized)
		return
	}
	rel := "index.html"
	if len(parts) == 2 && strings.TrimSpace(parts[1]) != "" {
		rel = parts[1]
	}
	target, err := resolveContainedWorkspacePath(projectRoot, rel)
	if err != nil {
		http.Error(w, "forbidden path", http.StatusForbidden)
		return
	}
	info, err := os.Stat(target)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if info.IsDir() {
		target = filepath.Join(target, "index.html")
		if _, err := os.Stat(target); err != nil {
			http.NotFound(w, r)
			return
		}
	}

	// Allow same-origin framing exclusively for the workspace preview iframe
	w.Header().Set("X-Frame-Options", "SAMEORIGIN")
	w.Header().Set("Content-Security-Policy", "default-src 'self' 'unsafe-inline' 'unsafe-eval' data: blob:; img-src 'self' data: blob:; media-src 'self' data: blob:; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline' 'unsafe-eval' blob:; object-src 'none'; frame-ancestors 'self'")
	w.Header().Set("Cache-Control", "no-store")

	ext := strings.ToLower(filepath.Ext(target))
	if ext == ".html" || ext == ".htm" {
		data, err := os.ReadFile(target)
		if err != nil {
			http.Error(w, "failed to read file", http.StatusInternalServerError)
			return
		}
		htmlStr := string(data)
		low := strings.ToLower(htmlStr)
		if idx := strings.Index(low, "<head>"); idx >= 0 {
			htmlStr = htmlStr[:idx+6] + previewConsoleBridgeSnippet + htmlStr[idx+6:]
		} else {
			htmlStr = previewConsoleBridgeSnippet + htmlStr
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.Method == http.MethodHead {
			return
		}
		_, _ = w.Write([]byte(htmlStr))
		return
	}

	if ct := mime.TypeByExtension(ext); ct != "" {
		w.Header().Set("Content-Type", ct)
	} else if ext == ".js" || ext == ".mjs" {
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	}
	http.ServeFile(w, r, target)
}

func (s *RemoteServer) handleRemoteFilesList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	project, err := s.resolveAuthorizedProject(r.URL.Query().Get("project"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	skipDirs := map[string]bool{".git": true, "node_modules": true, "__pycache__": true, ".venv": true, "build": true, "dist": true, ".localcode": true}
	type fileEntry struct {
		Path  string `json:"path"`
		IsDir bool   `json:"is_dir"`
		Size  int64  `json:"size"`
	}
	out := []fileEntry{}
	_ = filepath.WalkDir(project, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || path == project {
			return nil
		}
		if d.IsDir() && skipDirs[d.Name()] {
			return filepath.SkipDir
		}
		rel, err := filepath.Rel(project, path)
		if err != nil {
			return nil
		}
		if len(out) >= 400 {
			return filepath.SkipAll
		}
		var sz int64
		if !d.IsDir() {
			if info, err := d.Info(); err == nil {
				sz = info.Size()
			}
		}
		out = append(out, fileEntry{Path: filepath.ToSlash(rel), IsDir: d.IsDir(), Size: sz})
		return nil
	})
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		return out[i].Path < out[j].Path
	})
	w.Header().Set("Content-Type", "application/json")
	_ = writeJSON(w, map[string]any{"project": project, "files": out})
}

func (s *RemoteServer) handleRemoteFileContent(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	project, err := s.resolveAuthorizedProject(r.URL.Query().Get("project"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	rel := strings.TrimSpace(r.URL.Query().Get("path"))
	target, err := resolveContainedWorkspacePath(project, rel)
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	info, err := os.Stat(target)
	if err != nil || info.IsDir() {
		http.Error(w, "file not found", http.StatusNotFound)
		return
	}
	if info.Size() > remoteMaxFileReadBytes {
		http.Error(w, "file too large for mobile preview", http.StatusRequestEntityTooLarge)
		return
	}
	data, err := os.ReadFile(target)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = writeJSON(w, map[string]any{
		"path":    filepath.ToSlash(rel),
		"size":    info.Size(),
		"content": string(data),
	})
}

func (s *RemoteServer) handleRemoteFileSave(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s.state.mu.RLock()
	running := s.state.Running
	s.state.mu.RUnlock()
	if running {
		http.Error(w, "agent is running", http.StatusConflict)
		return
	}
	var req struct {
		Project string `json:"project"`
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := readJSON(io.LimitReader(r.Body, remoteMaxFileSaveBytes+4096), &req); err != nil {
		http.Error(w, "invalid save payload", http.StatusBadRequest)
		return
	}
	project, err := s.resolveAuthorizedProject(req.Project)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	target, err := resolveContainedWorkspacePath(project, req.Path)
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := os.WriteFile(target, []byte(req.Content), 0o644); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = writeJSON(w, map[string]any{"ok": true, "path": filepath.ToSlash(req.Path), "bytes": len(req.Content)})
}

func runGitQuiet(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-pager"}, args...)...)
	cmd.Dir = dir
	hideCommandWindow(cmd)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	return strings.TrimSpace(out.String()), err
}

func (s *RemoteServer) handleRemoteGitSummary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	project, err := s.resolveAuthorizedProject(r.URL.Query().Get("project"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	branch, brErr := runGitQuiet(ctx, project, "branch", "--show-current")
	isRepo := brErr == nil
	statusOut := ""
	diffOut := ""
	if isRepo {
		statusOut, _ = runGitQuiet(ctx, project, "status", "--short")
		diffOut, _ = runGitQuiet(ctx, project, "diff")
		if len(diffOut) > 64000 {
			diffOut = diffOut[:64000] + "\n... [diff truncated]"
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = writeJSON(w, map[string]any{
		"project": project,
		"is_repo": isRepo,
		"branch":  branch,
		"status":  statusOut,
		"diff":    diffOut,
	})
}

func (s *RemoteServer) handleRemoteGitAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Project string `json:"project"`
		Action  string `json:"action"` // "init" | "commit" | "revert_file"
		Path    string `json:"path"`
		Message string `json:"message"`
	}
	if err := readJSON(io.LimitReader(r.Body, 16384), &req); err != nil {
		http.Error(w, "invalid git action", http.StatusBadRequest)
		return
	}
	project, err := s.resolveAuthorizedProject(req.Project)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	var out string
	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "init":
		out, err = runGitQuiet(ctx, project, "init")
	case "commit":
		msg := strings.TrimSpace(req.Message)
		if msg == "" {
			http.Error(w, "commit message required", http.StatusBadRequest)
			return
		}
		_, _ = runGitQuiet(ctx, project, "add", "-A")
		out, err = runGitQuiet(ctx, project, "commit", "-m", msg)
	case "revert_file":
		if _, pErr := resolveContainedWorkspacePath(project, req.Path); pErr != nil {
			http.Error(w, pErr.Error(), http.StatusForbidden)
			return
		}
		out, err = runGitQuiet(ctx, project, "checkout", "--", req.Path)
	default:
		http.Error(w, "unsupported git action", http.StatusBadRequest)
		return
	}
	if err != nil {
		http.Error(w, strings.TrimSpace(out+" "+err.Error()), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = writeJSON(w, map[string]any{"ok": true, "output": out})
}

func (s *RemoteServer) handleRemotePTY(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Project string `json:"project"`
		Action  string `json:"action"` // "start" | "send" | "read" | "list" | "kill"
		Target  string `json:"target"`
		Command string `json:"command"`
		Text    string `json:"text"`
	}
	if err := readJSON(io.LimitReader(r.Body, 16384), &req); err != nil {
		http.Error(w, "invalid pty request", http.StatusBadRequest)
		return
	}
	project, err := s.resolveAuthorizedProject(req.Project)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	var res string
	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "start":
		res, err = s.state.executeAgentPTYAction(ctx, project, AgentAction{Action: "pty_start", Command: req.Command})
	case "send":
		res, err = s.state.executeAgentPTYAction(ctx, project, AgentAction{Action: "pty_send", Target: req.Target, Text: req.Text})
	case "read":
		res, err = s.state.executeAgentPTYAction(ctx, project, AgentAction{Action: "pty_read", Target: req.Target})
	case "list":
		res, err = s.state.executeAgentPTYAction(ctx, project, AgentAction{Action: "pty_list"})
	case "kill":
		res, err = s.state.executeAgentPTYAction(ctx, project, AgentAction{Action: "pty_kill", Target: req.Target})
	default:
		http.Error(w, "unsupported pty action", http.StatusBadRequest)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = writeJSON(w, map[string]any{"ok": true, "output": res})
}

func (s *RemoteServer) handleRemoteVerifyRuntime(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Project string `json:"project"`
		Entry   string `json:"entry"`
	}
	_ = readJSON(io.LimitReader(r.Body, 8192), &req)
	project, err := s.resolveAuthorizedProject(req.Project)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	report := RunGenericProjectRuntimeVerification(ctx, project, req.Entry)
	w.Header().Set("Content-Type", "application/json")
	_ = writeJSON(w, report)
}

func (s *RemoteServer) handleRemoteWorkspacePlan(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	project, err := s.resolveAuthorizedProject(r.URL.Query().Get("project"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	plan := loadWorkspacePlan(project)
	repoMap := buildLiveWorkspaceRepoMap(project)
	w.Header().Set("Content-Type", "application/json")
	_ = writeJSON(w, map[string]any{
		"project":  project,
		"plan":     plan,
		"repo_map": repoMap,
	})
}

func (s *RemoteServer) handleRemoteEcosystemStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s.state.mu.RLock()
	cfg := s.state.Config
	s.state.mu.RUnlock()
	mcps := []map[string]any{}
	for _, srv := range cfg.MCPServers {
		mcps = append(mcps, map[string]any{
			"name":      srv.Name,
			"enabled":   srv.Enabled,
			"transport": srv.Transport,
		})
	}
	modelName := strings.TrimSpace(cfg.LastModel)
	if modelName == "" {
		modelName = strings.TrimSpace(cfg.OllamaDefaultModel)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = writeJSON(w, map[string]any{
		"model":           modelName,
		"editing_engine":  cfg.EditingEngine,
		"headless_chrome": findHeadlessBrowserBinary() != "",
		"node_available":  commandExistsOnPath("node"),
		"mcp_servers":     mcps,
	})
}

func commandExistsOnPath(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}
