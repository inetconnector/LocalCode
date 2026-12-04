// SPDX-License-Identifier: Apache-2.0

package main

import "strings"

// ToolGroup classifies optional on-demand tool schemas so core prompts stay lean (~12 tools)
// instead of dumping 70 flat tool actions into every inference turn.
type ToolGroup string

const (
	ToolGroupCore     ToolGroup = "core"
	ToolGroupLSP      ToolGroup = "lsp"
	ToolGroupRefactor ToolGroup = "refactor"
	ToolGroupSwarm    ToolGroup = "swarm"
	ToolGroupBrowser  ToolGroup = "browser"
	ToolGroupDesktop  ToolGroup = "desktop"
	ToolGroupADB      ToolGroup = "adb"
	ToolGroupMCP      ToolGroup = "mcp"
	ToolGroupNOMA     ToolGroup = "noma"
)

// inferToolGroupsFromTask selects minimal on-demand tool groups based on task intent.
func inferToolGroupsFromTask(task string, explicitGroups []string) map[ToolGroup]bool {
	active := map[ToolGroup]bool{
		ToolGroupCore: true,
		ToolGroupLSP:  true,
	}
	for _, g := range explicitGroups {
		if norm := ToolGroup(strings.ToLower(strings.TrimSpace(g))); norm != "" {
			active[norm] = true
		}
	}
	lower := strings.ToLower(task)
	if containsAnyToken(lower, "refactor", "rename", "extract", "clean code", "complexity", "lcom", "clone", "comment", "docstring", "drift") {
		active[ToolGroupRefactor] = true
	}
	if containsAnyToken(lower, "swarm", "parallel", "worktree", "worker", "subagent", "multi-agent") {
		active[ToolGroupSwarm] = true
	}
	if containsAnyToken(lower, "browser", "playwright", "webpage", "http://", "https://", "localhost:") {
		active[ToolGroupBrowser] = true
	}
	if containsAnyToken(lower, "desktop", "window", "click", "screenshot", "gui", "uia") {
		active[ToolGroupDesktop] = true
	}
	if containsAnyToken(lower, "android", "adb", "apk", "gradle", "device", "phone") {
		active[ToolGroupADB] = true
	}
	if containsAnyToken(lower, "mcp", "server tool", "mcp_") {
		active[ToolGroupMCP] = true
	}
	if containsAnyToken(lower, "noma", "tms", "memory", "invariant", "verify", "z3", "proof") {
		active[ToolGroupNOMA] = true
	}
	return active
}

func containsAnyToken(s string, needles ...string) bool {
	for _, n := range needles {
		if strings.Contains(s, n) {
			return true
		}
	}
	return false
}

// adaptiveNativeToolDefinitions returns a lean, context-adaptive set of native tool schemas
// (~12 core tools always active + relevant on-demand specialty groups + enable_tool_group discovery).
func adaptiveNativeToolDefinitions(task string, explicitGroups []string) []ToolDefinition {
	active := inferToolGroupsFromTask(task, explicitGroups)
	base := nativeAgentToolDefinitions()
	// Core allowlist (always active)
	coreAllowed := map[string]bool{
		"read_file": true, "read_range": true, "list_files": true, "search_text": true,
		"file_outline": true, "subagent_analyze": true,
		"apply_patch": true, "replace_text": true, "write_file": true,
		"run_command": true, "run_tool": true, "build_project": true,
		"git": true, "git_status": true, "git_diff": true,
		"finish": true, "ask_user": true,
	}
	out := make([]ToolDefinition, 0, len(base)+8)
	seen := map[string]bool{}
	for _, td := range base {
		name := strings.ToLower(td.Name)
		include := coreAllowed[name]
		if !include {
			if (name == "lsp" || strings.HasPrefix(name, "lsp_")) && active[ToolGroupLSP] {
				include = true
			} else if strings.HasPrefix(name, "browser_") && active[ToolGroupBrowser] {
				include = true
			} else if strings.HasPrefix(name, "desktop_") && active[ToolGroupDesktop] {
				include = true
			} else if strings.HasPrefix(name, "adb_") && active[ToolGroupADB] {
				include = true
			} else if strings.HasPrefix(name, "mcp_") && active[ToolGroupMCP] {
				include = true
			} else if strings.Contains(name, "aider") {
				include = true
			}
		}
		if include && !seen[td.Name] {
			seen[td.Name] = true
			out = append(out, td)
		}
	}

	// Add Write-LSP & Refactoring tools when LSP/Refactor active
	if active[ToolGroupLSP] || active[ToolGroupRefactor] {
		extra := []ToolDefinition{
			{
				Name:        "lsp_rename",
				Description: "Compiler-exact symbol rename via LSP workspace/applyEdit + atomic SHA-256 transaction.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path":     map[string]any{"type": "string"},
						"line":     map[string]any{"type": "integer"},
						"column":   map[string]any{"type": "integer"},
						"new_name": map[string]any{"type": "string"},
					},
					"required": []string{"path", "line", "column", "new_name"},
				},
			},
			{
				Name:        "lsp_code_action",
				Description: "Query and apply compiler/LSP quick-fixes, extract method, or organize imports.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path":       map[string]any{"type": "string"},
						"start_line": map[string]any{"type": "integer"},
						"end_line":   map[string]any{"type": "integer"},
						"apply":      map[string]any{"type": "boolean"},
					},
					"required": []string{"path", "start_line"},
				},
			},
			{
				Name:        "lsp_diagnostics",
				Description: "Pull live compiler/LSP diagnostics for a file or workspace.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path": map[string]any{"type": "string"},
					},
				},
			},
		}
		for _, td := range extra {
			if !seen[td.Name] {
				seen[td.Name] = true
				out = append(out, td)
			}
		}
	}

	if active[ToolGroupSwarm] {
		td := ToolDefinition{
			Name:        "spawn_worker",
			Description: "Spawn a write-capable Builder/Verifier worker in an isolated git worktree.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"role":  map[string]any{"type": "string", "enum": []string{"explorer", "planner", "reviewer", "builder", "verifier", "integrator"}},
					"goal":  map[string]any{"type": "string"},
					"paths": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				},
				"required": []string{"role", "goal"},
			},
		}
		if !seen[td.Name] {
			seen[td.Name] = true
			out = append(out, td)
		}
	}

	// Always expose on-demand tool discovery so the model can activate any hidden group dynamically.
	if !seen["enable_tool_group"] {
		out = append(out, ToolDefinition{
			Name:        "enable_tool_group",
			Description: "Activate an optional tool group on demand (refactor, swarm, browser, desktop, adb, mcp, noma).",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"group": map[string]any{"type": "string", "enum": []string{"refactor", "swarm", "browser", "desktop", "adb", "mcp", "noma"}},
				},
				"required": []string{"group"},
			},
		})
	}
	return out
}
