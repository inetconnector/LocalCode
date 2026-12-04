// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"log"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type MCPServerConfig struct {
	Name          string            `json:"name"`
	DisplayName   string            `json:"display_name,omitempty"`
	Description   string            `json:"description,omitempty"`
	Enabled       bool              `json:"enabled"`
	Transport     string            `json:"transport"` // builtin | stdio | streamable-http
	Preset        string            `json:"preset,omitempty"`
	Command       string            `json:"command,omitempty"`
	Args          []string          `json:"args,omitempty"`
	URL           string            `json:"url,omitempty"`
	Env           map[string]string `json:"env,omitempty"`
	Headers       map[string]string `json:"headers,omitempty"`
	TimeoutSec    int               `json:"timeout_sec,omitempty"`
	AutoInstall   bool              `json:"auto_install,omitempty"`
	ProjectScoped bool              `json:"project_scoped,omitempty"`
	AuthEnv       string            `json:"auth_env,omitempty"`
	ReadOnly      bool              `json:"read_only,omitempty"`
}

type MCPServerStatus struct {
	Name         string   `json:"name"`
	DisplayName  string   `json:"display_name"`
	Preset       string   `json:"preset,omitempty"`
	Enabled      bool     `json:"enabled"`
	Installed    bool     `json:"installed"`
	Connected    bool     `json:"connected"`
	AuthRequired bool     `json:"auth_required,omitempty"`
	ToolCount    int      `json:"tool_count,omitempty"`
	Tools        []string `json:"tools,omitempty"`
	Version      string   `json:"version,omitempty"`
	Source       string   `json:"source,omitempty"`
	Error        string   `json:"error,omitempty"`
}

type Config struct {
	SchemaVersion              int               `json:"schema_version"`
	RootProjectDir             string            `json:"root_project_dir"`
	LastProject                string            `json:"last_project"`
	LastModel                  string            `json:"last_model"`
	ProjectAliases             map[string]string `json:"project_aliases,omitempty"`
	PinnedProjects             []string          `json:"pinned_projects,omitempty"`
	HiddenProjects             []string          `json:"hidden_projects,omitempty"`
	Memories                   []MemoryEntry     `json:"memories,omitempty"`
	Port                       int               `json:"port"`
	RemoteEnabled              bool              `json:"remote_enabled"`
	RemoteBindHost             string            `json:"remote_bind_host"`
	RemotePort                 int               `json:"remote_port"`
	RemoteAutoPair             bool              `json:"remote_auto_pair"`
	RemoteAndroidAutoUpdate    *bool             `json:"remote_android_auto_update,omitempty"`
	RemoteAndroidAPKPath       string            `json:"remote_android_apk_path,omitempty"`
	RemoteAndroidUpdateFeedURL string            `json:"remote_android_update_feed_url,omitempty"`
	RemoteDevices              []RemoteDevice    `json:"remote_devices,omitempty"`

	OllamaURL                         string   `json:"ollama_url"`
	NomaSupermodelEnabled             bool     `json:"noma_supermodel_enabled"`
	SetupDownloadsEnabled             bool     `json:"setup_downloads_enabled"`
	OllamaAutoInstall                 bool     `json:"ollama_auto_install"`
	OllamaAutoPull                    bool     `json:"ollama_auto_pull"`
	OllamaDefaultModel                string   `json:"ollama_default_model"`
	ComputeMeshEnabled                bool     `json:"computemesh_enabled"`
	ComputeMeshURL                    string   `json:"computemesh_url"`
	ComputeMeshAPIKey                 string   `json:"computemesh_api_key"`
	ComputeMeshLocalNodeURL           string   `json:"computemesh_local_node_url"`
	ComputeMeshAutoDetect             bool     `json:"computemesh_auto_detect"`
	EditingEngine                     string   `json:"editing_engine"` // native | aider | claude | opencode | claw
	AiderEnabled                      bool     `json:"aider_enabled"`
	AiderAutoInstall                  bool     `json:"aider_auto_install"`
	AiderVersion                      string   `json:"aider_version"`
	AiderExecutable                   string   `json:"aider_executable,omitempty"`
	AiderMainModel                    string   `json:"aider_main_model,omitempty"`
	AiderArchitectMode                bool     `json:"aider_architect_mode"`
	AiderArchitectModel               string   `json:"aider_architect_model,omitempty"`
	AiderEditorModel                  string   `json:"aider_editor_model,omitempty"`
	AiderEditFormat                   string   `json:"aider_edit_format"`
	AiderEditorEditFormat             string   `json:"aider_editor_edit_format"`
	AiderMapTokens                    int      `json:"aider_map_tokens"`
	AiderMaxChatHistoryTokens         int      `json:"aider_max_chat_history_tokens"`
	AiderAutoLint                     bool     `json:"aider_auto_lint"`
	AiderAutoTest                     bool     `json:"aider_auto_test"`
	AiderLintCommand                  string   `json:"aider_lint_command,omitempty"`
	AiderTestCommand                  string   `json:"aider_test_command,omitempty"`
	AiderUseGit                       bool     `json:"aider_use_git"`
	AiderAutoCommits                  bool     `json:"aider_auto_commits"`
	ClaudeCodeEnabled                 bool     `json:"claude_code_enabled"`
	ClaudeCodeAutoInstall             bool     `json:"claude_code_auto_install"`
	ClaudeCodeChannel                 string   `json:"claude_code_channel"`
	ClaudeCodeExecutable              string   `json:"claude_code_executable,omitempty"`
	ClaudeCodeModel                   string   `json:"claude_code_model,omitempty"`
	ClaudeCodePermissionMode          string   `json:"claude_code_permission_mode"`
	ClaudeCodeMaxTurns                int      `json:"claude_code_max_turns"`
	OpenCodeEnabled                   bool     `json:"opencode_enabled"`
	OpenCodeAutoInstall               bool     `json:"opencode_auto_install"`
	OpenCodeVersion                   string   `json:"opencode_version"`
	OpenCodeExecutable                string   `json:"opencode_executable,omitempty"`
	OpenCodeModel                     string   `json:"opencode_model,omitempty"`
	OpenCodeAgent                     string   `json:"opencode_agent,omitempty"`
	OpenCodeAutoApprove               bool     `json:"opencode_auto_approve"`
	ContextLength                     int      `json:"context_length"`
	ContextCompactionEnabled          bool     `json:"context_compaction_enabled"`
	ContextCompactionThresholdPercent int      `json:"context_compaction_threshold_percent"`
	ContextCompactionKeepRecent       int      `json:"context_compaction_keep_recent"`
	MaxAgentSteps                     int      `json:"max_agent_steps"`
	CommandTimeout                    int      `json:"command_timeout_seconds"`
	ModelTimeout                      int      `json:"model_timeout_seconds"`
	ApprovalMode                      string   `json:"approval_mode"` // strict | balanced | auto | dangerous
	SandboxMode                       string   `json:"sandbox_mode"`  // project | workspace | unrestricted
	OSSandboxEnabled                  bool     `json:"os_sandbox_enabled"`
	SandboxAllowedDomains             []string `json:"sandbox_allowed_domains,omitempty"`
	SandboxDeniedDomains              []string `json:"sandbox_denied_domains,omitempty"`
	NetworkEnabled                    bool     `json:"network_enabled"`
	InferenceProvider                 string   `json:"inference_provider,omitempty"` // auto | ollama | llamacpp | anthropic | openai | gemini
	PromptCachingEnabled              bool     `json:"prompt_caching_enabled"`
	ReasoningEffort                   string   `json:"reasoning_effort,omitempty"` // low | medium | high
	WebSearchProvider                 string   `json:"web_search_provider"`        // disabled | duckduckgo | ollama
	WebSearchAPIKeyEnv                string   `json:"web_search_api_key_env"`
	WebSearchMaxResults               int      `json:"web_search_max_results"`
	WebFetchMaxBytes                  int64    `json:"web_fetch_max_bytes"`
	ImageGeneratorProvider            string   `json:"image_generator_provider"` // disabled | automatic1111
	ImageGeneratorURL                 string   `json:"image_generator_url"`
	ImageGeneratorSteps               int      `json:"image_generator_steps"`
	ImageGeneratorCFGScale            float64  `json:"image_generator_cfg_scale"`

	GitEnabled        bool   `json:"git_enabled"`
	AutoStateUpdate   bool   `json:"auto_state_update"`
	StateFile         string `json:"state_file"`
	CreateProjectDocs bool   `json:"create_project_docs"`

	AllowedRoots           []string          `json:"allowed_roots"`
	BlockedCommandPatterns []string          `json:"blocked_command_patterns"`
	ApprovalRules          []ApprovalRule    `json:"approval_rules"`
	AutoApproveProjects    []string          `json:"auto_approve_projects,omitempty"`
	MCPServers             []MCPServerConfig `json:"mcp_servers"`

	// Desktop UI and workflow preferences. These values are persisted and
	// immediately applied by the embedded client; none of them are placeholders.
	UITheme              string            `json:"ui_theme"` // dark | light | system
	UIAccent             string            `json:"ui_accent"`
	UIBackground         string            `json:"ui_background"`
	UIForeground         string            `json:"ui_foreground"`
	UIFont               string            `json:"ui_font"`
	CodeFont             string            `json:"code_font"`
	UILeftWidth          int               `json:"ui_left_width"`
	UIRightWidth         int               `json:"ui_right_width"`
	UITerminalHeight     int               `json:"ui_terminal_height"`
	ShowBottomBar        bool              `json:"show_bottom_bar"`
	TerminalDock         string            `json:"terminal_dock"`       // bottom | right
	TerminalShell        string            `json:"terminal_shell"`      // powershell | cmd | wsl
	AgentEnvironment     string            `json:"agent_environment"`   // windows-native | wsl
	DefaultOpenTarget    string            `json:"default_open_target"` // explorer | vscode | visualstudio
	Language             string            `json:"language"`
	ResponseSpeed        string            `json:"response_speed"` // fast | balanced | thorough
	ProfileName          string            `json:"profile_name"`
	AvatarInitials       string            `json:"avatar_initials"`
	UserInstructions     string            `json:"user_instructions"`
	PreferredLanguage    string            `json:"preferred_language"`
	VoiceEnabled         bool              `json:"voice_enabled"`
	PetEnabled           bool              `json:"pet_enabled"`
	PetName              string            `json:"pet_name"`
	Shortcuts            map[string]string `json:"shortcuts"`
	HookBeforeTask       string            `json:"hook_before_task"`
	HookAfterTask        string            `json:"hook_after_task"`
	HookBeforeTool       string            `json:"hook_before_tool"`
	HookAfterTool        string            `json:"hook_after_tool"`
	EnvironmentVars      map[string]string `json:"environment_vars"`
	AutoDiscoverTools    bool              `json:"auto_discover_tools"`
	AutoResearchToolHelp bool              `json:"auto_research_tool_help"`
	ToolOverrides        map[string]string `json:"tool_overrides"`
}

type MemoryEntry struct {
	ID        string    `json:"id"`
	Scope     string    `json:"scope"` // project | global
	Project   string    `json:"project,omitempty"`
	Content   string    `json:"content"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type RemoteDevice struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	TokenHash  string    `json:"token_hash"`
	PairedAt   time.Time `json:"paired_at"`
	LastSeenAt time.Time `json:"last_seen_at,omitempty"`
}

type Attachment struct {
	Name string `json:"name"`
	MIME string `json:"mime"`
	Data string `json:"data"`
	Size int64  `json:"size,omitempty"`
}

type AttachmentSummary struct {
	Name string `json:"name"`
	MIME string `json:"mime,omitempty"`
	Size int64  `json:"size,omitempty"`
}

type ModelInfo struct {
	Name       string `json:"name"`
	Size       int64  `json:"size,omitempty"`
	ModifiedAt string `json:"modified_at,omitempty"`
}

type SwarmSubagentEntry struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Role        string `json:"role"`
	Status      string `json:"status"` // running | completed | failed
	Wave        int    `json:"wave"`
	Task        string `json:"task,omitempty"`
	Workspace   string `json:"workspace,omitempty"`
	Model       string `json:"model,omitempty"`
	Summary     string `json:"summary,omitempty"`
	StartedAt   string `json:"started_at,omitempty"`
	CompletedAt string `json:"completed_at,omitempty"`
	DurationMs  int64  `json:"duration_ms,omitempty"`
}

type Status struct {
	App                   string               `json:"app"`
	Version               string               `json:"version"`
	CurrentThread         string               `json:"current_thread,omitempty"`
	Capabilities          []string             `json:"capabilities,omitempty"`
	OllamaOnline          bool                 `json:"ollama_online"`
	OllamaURL             string               `json:"ollama_url,omitempty"`
	OllamaError           string               `json:"ollama_error,omitempty"`
	NomaSupermodelEnabled bool                 `json:"noma_supermodel_enabled"`
	SwarmWave             int                  `json:"swarm_wave,omitempty"`
	SwarmActiveCount      int                  `json:"swarm_active_count,omitempty"`
	SwarmAgents           []SwarmSubagentEntry `json:"swarm_agents,omitempty"`
	ComputeMeshOnline     bool                 `json:"computemesh_online"`
	ComputeMeshURL        string               `json:"computemesh_url,omitempty"`
	ComputeMeshNode       string               `json:"computemesh_node,omitempty"`
	ComputeMeshGPU        string               `json:"computemesh_gpu,omitempty"`
	ComputeMeshVRAM       string               `json:"computemesh_vram,omitempty"`
	ComputeMeshKeyMasked  string               `json:"computemesh_key_masked,omitempty"`
	ComputeMeshError      string               `json:"computemesh_error,omitempty"`
	EditingEngine         string               `json:"editing_engine"`
	AiderInstalled        bool                 `json:"aider_installed"`
	AiderVersion          string               `json:"aider_version,omitempty"`
	EngineInstalled       bool                 `json:"engine_installed"`
	EngineVersion         string               `json:"engine_version,omitempty"`
	EngineExecutable      string               `json:"engine_executable,omitempty"`
	EngineAuthenticated   bool                 `json:"engine_authenticated"`
	EngineError           string               `json:"engine_error,omitempty"`
	Models                []ModelInfo          `json:"models"`
	SelectedModel         string               `json:"selected_model"`
	GPU                   string               `json:"gpu,omitempty"`
	RootDir               string               `json:"root_dir"`
	Project               string               `json:"project,omitempty"`
	Running               bool                 `json:"running"`
	RunningProjects       []string             `json:"running_projects,omitempty"`
	ActiveRunsCount       int                  `json:"active_runs_count,omitempty"`
	GitAvailable          bool                 `json:"git_available"`
	MCPCount              int                  `json:"mcp_count"`
	RunID                 string               `json:"run_id,omitempty"`
	RunPhase              string               `json:"run_phase,omitempty"`
	RunStartedAt          time.Time            `json:"run_started_at,omitempty"`
	LastProgressAt        time.Time            `json:"last_progress_at,omitempty"`
	ResolvedLanguage      string               `json:"resolved_language"`
	SystemLanguage        string               `json:"system_language"`
	SupportedLanguages    []string             `json:"supported_languages"`
}

type UIEvent struct {
	ID           string              `json:"id"`
	ThreadID     string              `json:"thread_id,omitempty"`
	Type         string              `json:"type"`
	Message      string              `json:"message,omitempty"`
	Detail       string              `json:"detail,omitempty"`
	Action       string              `json:"action,omitempty"`
	Path         string              `json:"path,omitempty"`
	Command      string              `json:"command,omitempty"`
	Preview      string              `json:"preview,omitempty"`
	Attachments  []AttachmentSummary `json:"attachments,omitempty"`
	CheckpointID string              `json:"checkpoint_id,omitempty"`
	Timestamp    time.Time           `json:"timestamp"`
}

type PendingAction struct {
	ID      string
	Action  AgentAction
	Preview string
	Result  chan ApprovalDecision
}

type AgentContinuation struct {
	Project         string
	ThreadID        string
	Model           string
	Question        string
	Messages        []OllamaMessage
	SuggestedAction *AgentAction
	OriginalTask    string
	CompactionCount int
}

type AppState struct {
	mu sync.RWMutex

	Config Config
	Ollama *OllamaClient

	Project          string
	Model            string
	Running          bool
	Cancel           context.CancelFunc
	RunID            string
	RunPhase         string
	RunStartedAt     time.Time
	LastProgressAt   time.Time
	LiveStreamText   string
	LiveThinking     string
	LiveStreamTokens int
	LiveStreamTPS    float64
	LiveUsage        UsageMetrics
	PendingToolCalls []ToolCall
	Recovery         *RunRecoveryState
	Steering         agentSteeringState

	Events                []UIEvent
	Pending               *PendingAction
	Continuation          *AgentContinuation
	DiffHunkDecisions     map[string]DiffHunkDecision
	Threads               map[string]*ChatThread
	CurrentThread         string
	RemoteListenAddr      string
	RemoteURLs            []string
	RemoteTLSFingerprint  string
	RemotePairing         *RemotePairingState
	ActiveRuns            map[string]*ActiveAgentRun
	RunningProjects       map[string]int
	PendingRemotePairings map[string]*PendingRemotePairing
	SwarmWave             int
	SwarmAgents           []SwarmSubagentEntry
	RunProgress           *RunProgressState
	PTY                   *PTYManager
	LockscreenTokens      *LockscreenActionTokenManager
	RelayPairing          *ActiveRelayPairingState
	PushTargets           map[string]PushTarget

	LastTask         string
	LastSummary      string
	ActionLog        []string
	LastAiderBackup  string
	LastEngineBackup string

	subscribers         map[chan UIEvent]struct{}
	threadSaveCh        chan map[string]*ChatThread
	threadSaveStop      chan struct{}
	threadSaveDone      chan struct{}
	threadSaveCloseOnce sync.Once
}

type ActiveAgentRun struct {
	ID             string             `json:"id"`
	Project        string             `json:"project"`
	ThreadID       string             `json:"thread_id"`
	Model          string             `json:"model"`
	Phase          string             `json:"phase"`
	StartedAt      time.Time          `json:"started_at"`
	LastProgressAt time.Time          `json:"last_progress_at"`
	Cancel         context.CancelFunc `json:"-"`
}

type RemotePairingState struct {
	CodeHash       string
	ExpiresAt      time.Time
	FailedAttempts int
}

type PendingRemotePairing struct {
	ID         string        `json:"id"`
	DeviceName string        `json:"device_name"`
	ClientIP   string        `json:"client_ip"`
	CreatedAt  time.Time     `json:"created_at"`
	ExpiresAt  time.Time     `json:"expires_at"`
	Status     string        `json:"status"` // pending | approved | rejected | expired
	Token      string        `json:"token,omitempty"`
	Device     RemoteDevice  `json:"device,omitempty"`
	DoneCh     chan struct{} `json:"-"`
}

func NewAppState(cfg Config, ollama *OllamaClient) *AppState {
	if ollama != nil {
		ollama.NomaSupermodelEnabled = cfg.NomaSupermodelEnabled
	}
	threads := loadThreads()
	recovery := loadRecoverableRun()
	state := &AppState{
		Config:                cfg,
		Ollama:                ollama,
		Project:               cfg.LastProject,
		Model:                 cfg.LastModel,
		Recovery:              recovery,
		Threads:               threads,
		subscribers:           make(map[chan UIEvent]struct{}),
		PendingRemotePairings: make(map[string]*PendingRemotePairing),
		ActiveRuns:            make(map[string]*ActiveAgentRun),
		RunningProjects:       make(map[string]int),
		PushTargets:           make(map[string]PushTarget),
		threadSaveCh:          make(chan map[string]*ChatThread, 1),
		threadSaveStop:        make(chan struct{}),
		threadSaveDone:        make(chan struct{}),
	}
	go state.threadSaveWorker()
	if cfg.LastProject != "" {
		var latest *ChatThread
		for _, t := range threads {
			if t.Project == cfg.LastProject && !t.Archived && (latest == nil || t.UpdatedAt.After(latest.UpdatedAt)) {
				latest = t
			}
		}
		if latest != nil {
			state.CurrentThread = latest.ID
			state.Events = append([]UIEvent(nil), latest.Events...)
			if latest.Model != "" {
				state.Model = latest.Model
			}
		}
	}
	if recovery != nil {
		if thread := threads[recovery.ThreadID]; thread != nil && !thread.Archived && strings.EqualFold(filepath.Clean(thread.Project), filepath.Clean(recovery.Project)) {
			state.CurrentThread = thread.ID
			state.Events = append([]UIEvent(nil), thread.Events...)
		}
		state.AddEvent(recoveryStartupEvent(cfg, recovery))
	}
	return state
}

func (s *AppState) IsProjectRunning(project string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.isProjectRunningLocked(project)
}

func (s *AppState) isProjectRunningLocked(project string) bool {
	if project == "" {
		return false
	}
	clean := filepath.Clean(project)
	hasTrackedRuns := len(s.RunningProjects) > 0 || len(s.ActiveRuns) > 0
	for p, count := range s.RunningProjects {
		if count > 0 && strings.EqualFold(filepath.Clean(p), clean) {
			return true
		}
	}
	for _, run := range s.ActiveRuns {
		if run != nil && strings.EqualFold(filepath.Clean(run.Project), clean) {
			return true
		}
	}
	if !hasTrackedRuns && s.Running && strings.EqualFold(filepath.Clean(s.Project), clean) {
		return true
	}
	return false
}

func (s *AppState) GetRunningProjects() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.GetRunningProjectsLocked()
}

func (s *AppState) GetRunningProjectsLocked() []string {
	seen := make(map[string]bool)
	var out []string
	hasTrackedRuns := len(s.RunningProjects) > 0 || len(s.ActiveRuns) > 0
	for p, count := range s.RunningProjects {
		clean := filepath.Clean(p)
		if count > 0 && !seen[clean] {
			seen[clean] = true
			out = append(out, p)
		}
	}
	for _, run := range s.ActiveRuns {
		if run != nil && run.Project != "" {
			clean := filepath.Clean(run.Project)
			if !seen[clean] {
				seen[clean] = true
				out = append(out, run.Project)
			}
		}
	}
	if !hasTrackedRuns && s.Running && s.Project != "" {
		clean := filepath.Clean(s.Project)
		if !seen[clean] {
			seen[clean] = true
			out = append(out, s.Project)
		}
	}
	return out
}

func (s *AppState) RegisterActiveRun(run *ActiveAgentRun) {
	if run == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ActiveRuns == nil {
		s.ActiveRuns = make(map[string]*ActiveAgentRun)
	}
	if s.RunningProjects == nil {
		s.RunningProjects = make(map[string]int)
	}
	s.ActiveRuns[run.ID] = run
	if run.Project != "" {
		s.RunningProjects[run.Project]++
	}
	s.Running = len(s.ActiveRuns) > 0
}

func (s *AppState) UnregisterActiveRun(runID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	run, exists := s.ActiveRuns[runID]
	if exists {
		delete(s.ActiveRuns, runID)
		if run != nil && run.Project != "" {
			s.RunningProjects[run.Project]--
			if s.RunningProjects[run.Project] <= 0 {
				delete(s.RunningProjects, run.Project)
			}
		}
	}
	s.Running = len(s.ActiveRuns) > 0
	if !s.Running {
		s.RunPhase = "idle"
	}
}

func (s *AppState) IsThreadRunning(threadID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.isThreadRunningLocked(threadID)
}

func (s *AppState) isThreadRunningLocked(threadID string) bool {
	if threadID == "" {
		return s.Running
	}
	for _, r := range s.ActiveRuns {
		if r != nil && r.ThreadID == threadID {
			return true
		}
	}
	if s.Running && s.CurrentThread == threadID {
		return true
	}
	return false
}

func (s *AppState) GetActiveRunForThread(threadID string) *ActiveAgentRun {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.getActiveRunForThreadLocked(threadID)
}

func (s *AppState) getActiveRunForThreadLocked(threadID string) *ActiveAgentRun {
	for _, r := range s.ActiveRuns {
		if r != nil && r.ThreadID == threadID {
			return r
		}
	}
	if s.Running && s.CurrentThread == threadID {
		return &ActiveAgentRun{
			ID:             s.RunID,
			Project:        s.Project,
			ThreadID:       s.CurrentThread,
			Model:          s.Model,
			Phase:          s.RunPhase,
			StartedAt:      s.RunStartedAt,
			LastProgressAt: s.LastProgressAt,
			Cancel:         s.Cancel,
		}
	}
	return nil
}

func (s *AppState) AddEvent(ev UIEvent) {
	s.mu.Lock()
	targetThreadID := ev.ThreadID
	if targetThreadID == "" {
		targetThreadID = s.CurrentThread
		ev.ThreadID = targetThreadID
	}
	if s.Running {
		s.LastProgressAt = time.Now()
	}
	if ev.ID == "" {
		ev.ID = newID()
	}
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now()
	}
	if targetThreadID == s.CurrentThread || targetThreadID == "" {
		s.Events = append(s.Events, ev)
		if len(s.Events) > 500 {
			s.Events = append([]UIEvent(nil), s.Events[len(s.Events)-500:]...)
		}
	}
	if targetThreadID != "" {
		if t := s.Threads[targetThreadID]; t != nil {
			t.Events = append(t.Events, ev)
			if len(t.Events) > 500 {
				t.Events = append([]UIEvent(nil), t.Events[len(t.Events)-500:]...)
			}
			t.UpdatedAt = ev.Timestamp
			if s.Model != "" && t.Model == "" {
				t.Model = s.Model
			}
		}
	}
	threadSnapshot := make(map[string]*ChatThread, len(s.Threads))
	for id, t := range s.Threads {
		if t == nil {
			continue
		}
		copy := *t
		copy.Events = append([]UIEvent(nil), t.Events...)
		threadSnapshot[id] = &copy
	}
	subs := make([]chan UIEvent, 0, len(s.subscribers))
	for ch := range s.subscribers {
		subs = append(subs, ch)
	}
	journalRunID := ""
	if s.Running {
		journalRunID = s.RunID
	}
	s.mu.Unlock()
	s.queueThreadSave(threadSnapshot)
	if journalRunID != "" {
		s.journalRunEvent(journalRunID, ev)
	}

	for _, ch := range subs {
		select {
		case ch <- ev:
		default:
		}
	}
}

func (s *AppState) queueThreadSave(snapshot map[string]*ChatThread) {
	if s.threadSaveCh == nil || s.threadSaveStop == nil {
		if err := saveThreads(snapshot); err != nil {
			log.Printf("saving chat threads failed: %v", err)
		}
		return
	}
	select {
	case <-s.threadSaveStop:
		return
	default:
	}
	select {
	case s.threadSaveCh <- snapshot:
		return
	default:
	}
	// Replace an older pending snapshot with the newest complete state. The
	// background writer is the sole file writer, so temporary files never race.
	select {
	case <-s.threadSaveCh:
	default:
	}
	select {
	case <-s.threadSaveStop:
		return
	case s.threadSaveCh <- snapshot:
	default:
	}
}

func (s *AppState) threadSaveWorker() {
	defer close(s.threadSaveDone)
	for {
		select {
		case snapshot := <-s.threadSaveCh:
			// Briefly coalesce event bursts without delaying the agent or the UI.
			timer := time.NewTimer(120 * time.Millisecond)
		coalesce:
			for {
				select {
				case newer := <-s.threadSaveCh:
					snapshot = newer
				case <-timer.C:
					break coalesce
				case <-s.threadSaveStop:
					if !timer.Stop() {
						select {
						case <-timer.C:
						default:
						}
					}
					for {
						select {
						case newer := <-s.threadSaveCh:
							snapshot = newer
						default:
							if err := saveThreads(snapshot); err != nil {
								log.Printf("saving chat threads failed during shutdown: %v", err)
							}
							return
						}
					}
				}
			}
			if err := saveThreads(snapshot); err != nil {
				log.Printf("saving chat threads failed: %v", err)
			}
		case <-s.threadSaveStop:
			var latest map[string]*ChatThread
			for {
				select {
				case snapshot := <-s.threadSaveCh:
					latest = snapshot
				default:
					if latest != nil {
						if err := saveThreads(latest); err != nil {
							log.Printf("saving chat threads failed during shutdown: %v", err)
						}
					}
					return
				}
			}
		}
	}
}

// ActiveRelayPairingState holds public-facing metadata of the active E2EE relay pairing session.
// Ephemeral private ECDH keys, auth secrets, and the live outbound bridge stay strictly in memory
// (unexported, never serialized to JSON or disk).
type ActiveRelayPairingState struct {
	SessionID   string                  `json:"session_id"`
	RelayURL    string                  `json:"relay_url"`
	PairingURI  string                  `json:"pairing_uri"`
	Fingerprint string                  `json:"fingerprint"`
	CreatedAt   time.Time               `json:"created_at"`
	ExpiresAt   time.Time               `json:"expires_at"`
	TunnelLive  bool                    `json:"tunnel_live"`
	privateKey  *ecdh.PrivateKey        `json:"-"`
	authSecret  []byte                  `json:"-"`
	bridge      *RelayWorkstationBridge `json:"-"`
}

// EnsureLockscreenTokenManager lazily initializes the cryptographic single-use token
// manager used for out-of-band lockscreen approval actions.
func (s *AppState) EnsureLockscreenTokenManager() (*LockscreenActionTokenManager, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.LockscreenTokens == nil {
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, err
		}
		mgr, err := NewLockscreenActionTokenManager(key, LockscreenActionTokenDefaultTTL)
		if err != nil {
			return nil, err
		}
		s.LockscreenTokens = mgr
	}
	return s.LockscreenTokens, nil
}

// EnsurePTYManager lazily initializes the workspace-bounded PTYManager for AppState.
func (s *AppState) EnsurePTYManager() *PTYManager {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.PTY == nil {
		s.PTY = NewPTYManager(s.Config.RootProjectDir)
	}
	return s.PTY
}

// Close flushes the newest queued chat snapshot and stops the persistence
// worker and active PTY sessions. It is safe to call more than once.
func (s *AppState) Close() {
	defaultMCPManager.Close()
	if s == nil {
		return
	}
	s.mu.Lock()
	pty := s.PTY
	s.PTY = nil
	s.mu.Unlock()
	if pty != nil {
		pty.CloseAll()
	}
	if s.threadSaveStop == nil || s.threadSaveDone == nil {
		return
	}
	s.threadSaveCloseOnce.Do(func() {
		close(s.threadSaveStop)
		<-s.threadSaveDone
	})
}

func (s *AppState) Subscribe() chan UIEvent {
	ch := make(chan UIEvent, 32)
	s.mu.Lock()
	s.subscribers[ch] = struct{}{}
	s.mu.Unlock()
	return ch
}

func (s *AppState) Unsubscribe(ch chan UIEvent) {
	if ch == nil {
		return
	}
	// Do not close the data channel here. AddEvent intentionally snapshots
	// subscribers and sends after releasing s.mu; closing here could therefore
	// race with an already-snapshotted send and panic. Removing the channel from
	// the registry prevents future snapshots. At most one in-flight event can
	// still arrive, which is safe and bounded by the channel buffer.
	s.mu.Lock()
	delete(s.subscribers, ch)
	s.mu.Unlock()
}

func (s *AppState) Broadcast(ev UIEvent) {
	if ev.ID == "" {
		ev.ID = newID()
	}
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now()
	}
	s.mu.RLock()
	subs := make([]chan UIEvent, 0, len(s.subscribers))
	for c := range s.subscribers {
		subs = append(subs, c)
	}
	s.mu.RUnlock()
	for _, c := range subs {
		select {
		case c <- ev:
		default:
		}
	}
}
