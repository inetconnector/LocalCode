// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// ProgressStep represents one deterministic execution checklist step.
type ProgressStep struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"` // pending | in_progress | done | failed | skipped
}

// RunProgressState holds the live deterministic checklist, focus, and compact
// tool activity state for a run — completely independent of external LLMs.
type RunProgressState struct {
	RunID          string         `json:"run_id,omitempty"`
	TaskSummary    string         `json:"task_summary,omitempty"`
	Active         bool           `json:"active"`
	Steps          []ProgressStep `json:"steps"`
	Focus          string         `json:"focus,omitempty"`
	LastActivity   string         `json:"last_activity,omitempty"`
	SubagentCount  int            `json:"subagent_count"`
	BackgroundJobs int            `json:"background_jobs"`
	DigestSHA256   string         `json:"digest_sha256,omitempty"`
	UpdatedAt      time.Time      `json:"updated_at"`
}

var reProgressBulletLine = regexp.MustCompile(`^\s*(?:[-*]|\d+[.)])\s+(.{3,96})$`)

func cloneRunProgressState(src *RunProgressState) *RunProgressState {
	if src == nil {
		return nil
	}
	cp := *src
	if len(src.Steps) > 0 {
		cp.Steps = append([]ProgressStep(nil), src.Steps...)
	} else {
		cp.Steps = []ProgressStep{}
	}
	return &cp
}

func computeRunProgressDigest(p *RunProgressState) string {
	if p == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("localcode.progress.v1|")
	b.WriteString(strings.TrimSpace(p.RunID))
	b.WriteByte('|')
	b.WriteString(strings.TrimSpace(p.Focus))
	b.WriteByte('|')
	b.WriteString(strings.TrimSpace(p.LastActivity))
	for _, s := range p.Steps {
		b.WriteByte('|')
		b.WriteString(strings.TrimSpace(s.ID))
		b.WriteByte(':')
		b.WriteString(strings.TrimSpace(s.Status))
		b.WriteByte(':')
		b.WriteString(strings.TrimSpace(s.Title))
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

// buildDeterministicRunSteps derives a clean 3-6 step execution checklist purely
// locally from explicit task structure, workspace blueprint, or intent — zero LLM calls.
func buildDeterministicRunSteps(task string, intent taskIntent, blueprint *nomaArchitecturePlan, cfg Config) []ProgressStep {
	if blueprint != nil && len(blueprint.Modules) > 0 {
		steps := make([]ProgressStep, 0, len(blueprint.Modules)+2)
		steps = append(steps, ProgressStep{
			ID:     "inspect",
			Title:  localizeConfigText(cfg, "Projektstruktur & Architektur prüfen", "Inspect project structure and architecture"),
			Status: "done",
		})
		limit := len(blueprint.Modules)
		if limit > 5 {
			limit = 5
		}
		for i := 0; i < limit; i++ {
			mod := blueprint.Modules[i]
			label := strings.TrimSpace(mod.Path)
			if role := strings.TrimSpace(mod.Role); role != "" {
				label = truncateText(label+" — "+role, 72)
			}
			status := "pending"
			if i == 0 {
				status = "in_progress"
			}
			steps = append(steps, ProgressStep{
				ID:     fmt.Sprintf("mod-%d", i+1),
				Title:  label,
				Status: status,
			})
		}
		steps = append(steps, ProgressStep{
			ID:     "verify",
			Title:  localizeConfigText(cfg, "Tests & Laufzeit verifizieren", "Run tests and verify runtime"),
			Status: "pending",
		})
		return steps
	}

	// Extract explicit numbered/bulleted milestones if the user wrote a structured list.
	var explicit []ProgressStep
	for _, line := range strings.Split(strings.ReplaceAll(task, "\r\n", "\n"), "\n") {
		if m := reProgressBulletLine.FindStringSubmatch(line); len(m) == 2 {
			title := strings.TrimRight(strings.TrimSpace(m[1]), ".:;")
			if title != "" {
				explicit = append(explicit, ProgressStep{
					ID:     fmt.Sprintf("item-%d", len(explicit)+1),
					Title:  truncateText(title, 78),
					Status: "pending",
				})
			}
			if len(explicit) >= 6 {
				break
			}
		}
	}
	if len(explicit) >= 3 {
		explicit[0].Status = "in_progress"
		return explicit
	}

	lower := strings.ToLower(task)
	isBuildOrRelease := strings.Contains(lower, "build") || strings.Contains(lower, "release") ||
		strings.Contains(lower, "apk") || strings.Contains(lower, "aab") || strings.Contains(lower, "deploy")
	isAuditOrAnalyze := intent.Kind == "analyze" || intent.Kind == "inspect" ||
		strings.Contains(lower, "analys") || strings.Contains(lower, "audit") ||
		strings.Contains(lower, "review") || strings.Contains(lower, "prüf")

	if isBuildOrRelease {
		return []ProgressStep{
			{ID: "inspect", Title: localizeConfigText(cfg, "Projekt & Build-Konfiguration prüfen", "Inspect project and build configuration"), Status: "in_progress"},
			{ID: "implement", Title: localizeConfigText(cfg, "Änderungen & Konfiguration vorbereiten", "Prepare changes and configuration"), Status: "pending"},
			{ID: "verify", Title: localizeConfigText(cfg, "Tests, Linting & Build ausführen", "Run tests, lint checks, and build"), Status: "pending"},
			{ID: "finalize", Title: localizeConfigText(cfg, "Artefakte & Prüfsummen verifizieren", "Verify artifacts and checksums"), Status: "pending"},
		}
	}
	if isAuditOrAnalyze && intent.Kind != "edit" {
		return []ProgressStep{
			{ID: "inspect", Title: localizeConfigText(cfg, "Dateien & Einstiegspunkte erfassen", "Inspect files and entrypoints"), Status: "in_progress"},
			{ID: "analyze", Title: localizeConfigText(cfg, "Architektur & Status analysieren", "Analyze architecture and status"), Status: "pending"},
			{ID: "verify", Title: localizeConfigText(cfg, "Befunde am Code verifizieren", "Verify findings against code"), Status: "pending"},
			{ID: "finalize", Title: localizeConfigText(cfg, "Ergebnis strukturiert zusammenfassen", "Summarize verified results"), Status: "pending"},
		}
	}
	return []ProgressStep{
		{ID: "inspect", Title: localizeConfigText(cfg, "Projektstruktur & relevante Dateien prüfen", "Inspect project structure and files"), Status: "in_progress"},
		{ID: "implement", Title: localizeConfigText(cfg, "Änderungen gezielt umsetzen", "Implement code changes"), Status: "pending"},
		{ID: "verify", Title: localizeConfigText(cfg, "Tests & Prüfungen ausführen", "Run tests and verification checks"), Status: "pending"},
		{ID: "finalize", Title: localizeConfigText(cfg, "Diffs & Ergebnis final prüfen", "Verify final diffs and outcome"), Status: "pending"},
	}
}

func (s *AppState) initRunProgress(runID, task string, intent taskIntent, cfg Config) {
	steps := buildDeterministicRunSteps(task, intent, nil, cfg)
	focus := localizeConfigText(cfg, "Erfasse Projektstruktur und Kontext …", "Inspecting project structure and context …")
	if len(steps) > 0 {
		focus = steps[0].Title
	}
	s.mu.Lock()
	prog := &RunProgressState{
		RunID:          runID,
		TaskSummary:    truncateText(strings.TrimSpace(task), 200),
		Active:         true,
		Steps:          steps,
		Focus:          focus,
		LastActivity:   localizeConfigText(cfg, "Ausführungsplan deterministisch erstellt", "Created deterministic execution plan"),
		SubagentCount:  len(s.SwarmAgents),
		BackgroundJobs: len(s.ActiveRuns),
		UpdatedAt:      time.Now(),
	}
	prog.DigestSHA256 = computeRunProgressDigest(prog)
	s.RunProgress = prog
	if t := s.Threads[s.CurrentThread]; t != nil {
		t.RunProgress = cloneRunProgressState(prog)
	}
	snap := cloneRunProgressState(prog)
	s.mu.Unlock()
	s.emitRunProgressUpdate(snap)
}

func (s *AppState) syncRunProgressBlueprint(blueprint *nomaArchitecturePlan, task string, intent taskIntent, cfg Config) {
	if blueprint == nil || len(blueprint.Modules) == 0 {
		return
	}
	steps := buildDeterministicRunSteps(task, intent, blueprint, cfg)
	s.mu.Lock()
	if s.RunProgress == nil {
		s.RunProgress = &RunProgressState{Active: true}
	}
	s.RunProgress.Steps = steps
	s.RunProgress.Focus = localizeConfigText(cfg, "Architektur-Blueprint bereit – starte Umsetzung", "Architecture blueprint ready — starting implementation")
	s.RunProgress.LastActivity = localizeConfigText(cfg, fmt.Sprintf("Blueprint abgeleitet (%d Module)", len(blueprint.Modules)), fmt.Sprintf("Derived blueprint (%d modules)", len(blueprint.Modules)))
	s.RunProgress.SubagentCount = len(s.SwarmAgents)
	s.RunProgress.BackgroundJobs = len(s.ActiveRuns)
	s.RunProgress.UpdatedAt = time.Now()
	s.RunProgress.DigestSHA256 = computeRunProgressDigest(s.RunProgress)
	if t := s.Threads[s.CurrentThread]; t != nil {
		t.RunProgress = cloneRunProgressState(s.RunProgress)
	}
	snap := cloneRunProgressState(s.RunProgress)
	s.mu.Unlock()
	s.emitRunProgressUpdate(snap)
}

func formatCompactActionActivity(a AgentAction, cfg Config, finished bool) string {
	act := strings.ToLower(strings.TrimSpace(a.Action))
	target := strings.TrimSpace(a.Path)
	if target != "" {
		target = filepath.Base(filepath.ToSlash(target))
	}
	switch act {
	case "run_command", "run_tool", "build_project", "engine_test", "aider_test", "engine_lint", "aider_lint":
		cmd := strings.TrimSpace(a.Command)
		if cmd == "" && a.Tool != "" {
			cmd = strings.TrimSpace(a.Tool + " " + strings.Join(a.Args, " "))
		}
		if cmd == "" {
			cmd = act
		}
		cmd = truncateText(cmd, 68)
		if finished {
			return localizeConfigText(cfg, "Ausgeführt: "+cmd, "Ran "+cmd)
		}
		return localizeConfigText(cfg, "Führe aus: "+cmd, "Running "+cmd)
	case "write_file", "replace_text", "apply_patch", "delete_file", "aider_edit", "engine_edit", "lsp_rename", "lsp_code_action", "lsp_format", "refactor_apply", "cross_lang_rename":
		label := target
		if label == "" {
			label = act
		}
		if finished {
			return localizeConfigText(cfg, "Bearbeitet: "+label, "Edited "+label)
		}
		return localizeConfigText(cfg, "Bearbeite: "+label, "Editing "+label)
	case "read_file", "search_text", "list_files", "project_info", "subagent_analyze", "git":
		label := target
		if label == "" {
			label = strings.TrimSpace(a.Query)
		}
		if label == "" {
			label = strings.TrimSpace(strings.Join(a.Args, " "))
		}
		if label == "" {
			label = act
		}
		label = truncateText(label, 64)
		if finished {
			return localizeConfigText(cfg, "Geprüft: "+label, "Inspected "+label)
		}
		return localizeConfigText(cfg, "Prüfe: "+label, "Inspecting "+label)
	default:
		msg := strings.TrimSpace(a.Message)
		if msg == "" {
			msg = act
		}
		return truncateText(msg, 72)
	}
}

func classifyProgressStageForAction(a AgentAction) string {
	act := strings.ToLower(strings.TrimSpace(a.Action))
	switch act {
	case "write_file", "replace_text", "apply_patch", "delete_file", "aider_edit", "engine_edit",
		"create_svg_asset", "create_image_asset", "convert_image_asset", "render_asset",
		"lsp_rename", "lsp_code_action", "lsp_format", "refactor_apply", "cross_lang_rename", "copy_path", "move_path":
		return "implement"
	case "run_command", "run_tool", "build_project", "deploy_android", "engine_test", "aider_test", "engine_lint", "aider_lint":
		return "verify"
	case "finish":
		return "finalize"
	default:
		return "inspect"
	}
}

func advanceStepsToStage(steps []ProgressStep, stage string, actionPath string) {
	if len(steps) == 0 {
		return
	}
	targetIdx := -1
	normPath := strings.ToLower(filepath.ToSlash(strings.TrimSpace(actionPath)))
	if stage == "implement" && normPath != "" {
		base := strings.ToLower(filepath.Base(normPath))
		for i, st := range steps {
			low := strings.ToLower(st.Title)
			if strings.Contains(low, normPath) || (base != "" && strings.Contains(low, base)) {
				targetIdx = i
				break
			}
		}
	}
	if targetIdx < 0 {
		for i, st := range steps {
			if st.ID == stage {
				targetIdx = i
				break
			}
		}
	}
	if targetIdx < 0 {
		switch stage {
		case "inspect":
			targetIdx = 0
		case "implement":
			if len(steps) > 1 {
				targetIdx = 1
			} else {
				targetIdx = 0
			}
		case "verify":
			if len(steps) >= 2 {
				targetIdx = len(steps) - 2
			} else {
				targetIdx = len(steps) - 1
			}
		case "finalize":
			targetIdx = len(steps) - 1
		}
	}
	if targetIdx < 0 || targetIdx >= len(steps) {
		return
	}
	for i := 0; i < targetIdx; i++ {
		if steps[i].Status == "pending" || steps[i].Status == "in_progress" {
			steps[i].Status = "done"
		}
	}
	if steps[targetIdx].Status != "done" {
		steps[targetIdx].Status = "in_progress"
	}
}

func (s *AppState) updateRunProgressForActionStart(action AgentAction, cfg Config) {
	stage := classifyProgressStageForAction(action)
	activity := formatCompactActionActivity(action, cfg, false)
	s.mu.Lock()
	if s.RunProgress == nil {
		s.mu.Unlock()
		return
	}
	advanceStepsToStage(s.RunProgress.Steps, stage, action.Path)
	s.RunProgress.LastActivity = activity
	if msg := strings.TrimSpace(action.Message); msg != "" {
		s.RunProgress.Focus = truncateText(msg, 120)
	} else {
		s.RunProgress.Focus = activity
	}
	s.RunProgress.SubagentCount = len(s.SwarmAgents)
	s.RunProgress.BackgroundJobs = len(s.ActiveRuns)
	s.RunProgress.UpdatedAt = time.Now()
	s.RunProgress.DigestSHA256 = computeRunProgressDigest(s.RunProgress)
	if t := s.Threads[s.CurrentThread]; t != nil {
		t.RunProgress = cloneRunProgressState(s.RunProgress)
	}
	snap := cloneRunProgressState(s.RunProgress)
	s.mu.Unlock()
	s.emitRunProgressUpdate(snap)
}

func (s *AppState) updateRunProgressForActionResult(action AgentAction, ok bool, cfg Config) {
	activity := formatCompactActionActivity(action, cfg, true)
	s.mu.Lock()
	if s.RunProgress == nil {
		s.mu.Unlock()
		return
	}
	s.RunProgress.LastActivity = activity
	if !ok {
		s.RunProgress.Focus = localizeConfigText(cfg, "Prüfe Fehler & passe Schritt an: "+activity, "Investigating issue & adjusting step: "+activity)
	}
	s.RunProgress.SubagentCount = len(s.SwarmAgents)
	s.RunProgress.BackgroundJobs = len(s.ActiveRuns)
	s.RunProgress.UpdatedAt = time.Now()
	s.RunProgress.DigestSHA256 = computeRunProgressDigest(s.RunProgress)
	if t := s.Threads[s.CurrentThread]; t != nil {
		t.RunProgress = cloneRunProgressState(s.RunProgress)
	}
	snap := cloneRunProgressState(s.RunProgress)
	s.mu.Unlock()
	s.emitRunProgressUpdate(snap)
}

func (s *AppState) finishRunProgress(outcome string, cfg Config) {
	s.mu.Lock()
	if s.RunProgress == nil {
		s.mu.Unlock()
		return
	}
	switch outcome {
	case "done":
		for i := range s.RunProgress.Steps {
			if s.RunProgress.Steps[i].Status == "pending" || s.RunProgress.Steps[i].Status == "in_progress" {
				s.RunProgress.Steps[i].Status = "done"
			}
		}
		s.RunProgress.Focus = localizeConfigText(cfg, "Alle Schritte verifiziert abgeschlossen", "All steps verified and completed")
	case "cancelled":
		for i := range s.RunProgress.Steps {
			if s.RunProgress.Steps[i].Status == "in_progress" || s.RunProgress.Steps[i].Status == "pending" {
				s.RunProgress.Steps[i].Status = "skipped"
			}
		}
		s.RunProgress.Focus = localizeConfigText(cfg, "Ausführung abgebrochen", "Execution cancelled")
	default:
		for i := range s.RunProgress.Steps {
			if s.RunProgress.Steps[i].Status == "in_progress" {
				s.RunProgress.Steps[i].Status = "failed"
			}
		}
		s.RunProgress.Focus = localizeConfigText(cfg, "Ausführung beendet ("+outcome+")", "Execution stopped ("+outcome+")")
	}
	s.RunProgress.Active = false
	s.RunProgress.SubagentCount = len(s.SwarmAgents)
	s.RunProgress.BackgroundJobs = len(s.ActiveRuns)
	s.RunProgress.UpdatedAt = time.Now()
	s.RunProgress.DigestSHA256 = computeRunProgressDigest(s.RunProgress)
	if t := s.Threads[s.CurrentThread]; t != nil {
		t.RunProgress = cloneRunProgressState(s.RunProgress)
	}
	snap := cloneRunProgressState(s.RunProgress)
	s.mu.Unlock()
	s.emitRunProgressUpdate(snap)
}

func (s *AppState) emitRunProgressUpdate(snap *RunProgressState) {
	if snap == nil {
		return
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		return
	}
	// Broadcast to SSE subscribers without cluttering the persisted chat events log
	ev := UIEvent{
		ID:        newID(),
		ThreadID:  s.currentThreadID(),
		Type:      "progress_plan",
		Message:   snap.Focus,
		Detail:    string(raw),
		Timestamp: time.Now(),
	}
	s.mu.RLock()
	subs := make([]chan UIEvent, 0, len(s.subscribers))
	for ch := range s.subscribers {
		subs = append(subs, ch)
	}
	s.mu.RUnlock()
	for _, ch := range subs {
		select {
		case ch <- ev:
		default:
		}
	}
	// Best-effort non-blocking mirror to local AgentOS & NOMA Bridge dashboards
	go mirrorProgressToSuite(snap)
}

func (s *AppState) currentThreadID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.CurrentThread
}

func mirrorProgressToSuite(snap *RunProgressState) {
	if snap == nil {
		return
	}
	payload := map[string]any{
		"run_id":          snap.RunID,
		"source":          "localcode",
		"task_summary":    snap.TaskSummary,
		"active":          snap.Active,
		"steps":           snap.Steps,
		"focus":           snap.Focus,
		"last_activity":   snap.LastActivity,
		"subagent_count":  snap.SubagentCount,
		"background_jobs": snap.BackgroundJobs,
		"digest_sha256":   snap.DigestSHA256,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	agentosBase := strings.TrimRight(strings.TrimSpace(os.Getenv("AGENTOS_URL")), "/")
	if agentosBase == "" {
		agentosBase = "http://127.0.0.1:8000"
	}
	nomaBase := strings.TrimRight(strings.TrimSpace(os.Getenv("NOMA_BRIDGE_URL")), "/")
	if nomaBase == "" {
		nomaBase = "http://127.0.0.1:9090"
	}
	agentosSecret := strings.TrimSpace(os.Getenv("AGENTOS_API_SECRET"))
	client := &http.Client{Timeout: 650 * time.Millisecond}
	for _, endpoint := range []string{
		agentosBase + "/v1/progress",
		nomaBase + "/api/progress/sync",
	} {
		req, reqErr := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(raw))
		if reqErr != nil {
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		if agentosSecret != "" && strings.HasPrefix(endpoint, agentosBase) {
			req.Header.Set("X-AgentOS-Token", agentosSecret)
		}
		resp, doErr := client.Do(req)
		if doErr == nil && resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
	}
}
