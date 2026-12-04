// SPDX-License-Identifier: Apache-2.0

package main

// nativeAgentToolDefinitions returns the canonical structured tool schemas exposed to
// native tool-calling Frontier providers (filtered further by adaptiveNativeToolDefinitions).
func nativeAgentToolDefinitions() []ToolDefinition {
	return []ToolDefinition{
		{
			Name:        "list_files",
			Description: "List files and directories inside the project workspace.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path":      map[string]any{"type": "string", "description": "Optional relative directory path."},
					"max_depth": map[string]any{"type": "integer", "minimum": 1, "maximum": 8},
					"message":   map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "read_file",
			Description: "Read a file inside the project workspace with exact 1-based line numbers and optional start_line/end_line range.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path":       map[string]any{"type": "string", "description": "Relative file path."},
					"start_line": map[string]any{"type": "integer", "minimum": 1, "description": "Optional 1-based start line."},
					"end_line":   map[string]any{"type": "integer", "minimum": 1, "description": "Optional 1-based end line."},
					"message":    map[string]any{"type": "string"},
				},
				"required": []string{"path"},
			},
		},
		{
			Name:        "search_text",
			Description: "Search text or regex across files inside the project workspace with optional glob filter and context lines.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query":         map[string]any{"type": "string", "description": "Text or regex pattern to search."},
					"path":          map[string]any{"type": "string", "description": "Optional subdirectory to narrow search."},
					"regex":         map[string]any{"type": "boolean", "description": "Interpret query as a regular expression."},
					"glob":          map[string]any{"type": "string", "description": "Optional file glob filter (e.g. '*.py', '*.go')."},
					"context_lines": map[string]any{"type": "integer", "minimum": 0, "maximum": 5},
					"max_results":   map[string]any{"type": "integer", "minimum": 1, "maximum": 150},
					"message":       map[string]any{"type": "string"},
				},
				"required": []string{"query"},
			},
		},
		{
			Name:        "file_outline",
			Description: "Return a compact line-numbered outline of top-level functions, types, and classes in a file.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path":    map[string]any{"type": "string", "description": "Relative file path."},
					"message": map[string]any{"type": "string"},
				},
				"required": []string{"path"},
			},
		},
		{
			Name:        "apply_patch",
			Description: "Apply a multi-hunk unified diff or *** Begin Patch / *** End Patch payload atomically.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"patch":   map[string]any{"type": "string", "minLength": 1},
					"message": map[string]any{"type": "string"},
				},
				"required": []string{"patch"},
			},
		},
		{
			Name:        "replace_text",
			Description: "Replace an exact text block inside an existing workspace file.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path":     map[string]any{"type": "string"},
					"old_text": map[string]any{"type": "string", "minLength": 1},
					"new_text": map[string]any{"type": "string"},
					"message":  map[string]any{"type": "string"},
				},
				"required": []string{"path", "old_text"},
			},
		},
		{
			Name:        "write_file",
			Description: "Create or overwrite a workspace file with complete non-empty content.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path":    map[string]any{"type": "string"},
					"content": map[string]any{"type": "string", "minLength": 1},
					"message": map[string]any{"type": "string"},
				},
				"required": []string{"path", "content"},
			},
		},
		{
			Name:        "run_command",
			Description: "Execute a workspace command inside the configured sandbox and approval policy.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"command": map[string]any{"type": "string"},
					"message": map[string]any{"type": "string"},
				},
				"required": []string{"command"},
			},
		},
		{
			Name:        "git",
			Description: "Run a read-only or controlled git operation inside the workspace.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"args":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"message": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "delete_file",
			Description: "Delete an existing file inside the project workspace.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path":    map[string]any{"type": "string"},
					"message": map[string]any{"type": "string"},
				},
				"required": []string{"path"},
			},
		},
		{
			Name:        "lsp",
			Description: "Query Language Server Protocol (diagnostics, definition, references, hover, document_symbols) on a workspace file.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":      map[string]any{"type": "string", "description": "diagnostics | definition | references | hover | document_symbols | workspace_symbol"},
					"subaction": map[string]any{"type": "string", "description": "Alias for name: diagnostics | definition | references | hover | document_symbols"},
					"path":      map[string]any{"type": "string"},
					"line":      map[string]any{"type": "integer"},
					"character": map[string]any{"type": "integer"},
					"message":   map[string]any{"type": "string"},
				},
				"required": []string{"path"},
			},
		},
		{
			Name:        "run_tool",
			Description: "Run a discovered workspace CLI/build/test tool (e.g. pytest, go, cargo, node) with explicit args.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tool":    map[string]any{"type": "string"},
					"args":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"message": map[string]any{"type": "string"},
				},
				"required": []string{"tool"},
			},
		},
		{
			Name:        "build_project",
			Description: "Run the detected build/test pipeline for the current workspace.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"message": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "pty_start",
			Description: "Start a persistent interactive PTY terminal session inside the workspace.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path":    map[string]any{"type": "string", "description": "Optional working directory relative to project root."},
					"command": map[string]any{"type": "string", "description": "Optional initial command to write into the PTY."},
					"width":   map[string]any{"type": "integer"},
					"height":  map[string]any{"type": "integer"},
					"message": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "pty_send",
			Description: "Write input text/keys to a running persistent PTY session.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"target":  map[string]any{"type": "string", "description": "PTY session ID."},
					"text":    map[string]any{"type": "string", "description": "Input string to send."},
					"message": map[string]any{"type": "string"},
				},
				"required": []string{"target", "text"},
			},
		},
		{
			Name:        "pty_read",
			Description: "Read recent buffered output from a running persistent PTY session.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"target":  map[string]any{"type": "string", "description": "PTY session ID."},
					"message": map[string]any{"type": "string"},
				},
				"required": []string{"target"},
			},
		},
		{
			Name:        "pty_list",
			Description: "List active persistent PTY sessions.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"message": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "pty_kill",
			Description: "Terminate and close a persistent PTY session.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"target":  map[string]any{"type": "string", "description": "PTY session ID."},
					"message": map[string]any{"type": "string"},
				},
				"required": []string{"target"},
			},
		},
		{
			Name:        "spawn_subagent",
			Description: "Delegate a scoped read-only exploration, planning, or review task to a governed subagent.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":    map[string]any{"type": "string", "description": "Subagent role (explorer, planner, reviewer, auditor)."},
					"task":    map[string]any{"type": "string", "description": "Clear actionable prompt for the subagent."},
					"message": map[string]any{"type": "string"},
				},
				"required": []string{"task"},
			},
		},
		{
			Name:        "web_search",
			Description: "Search the web when network access is enabled.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query":       map[string]any{"type": "string"},
					"max_results": map[string]any{"type": "integer"},
					"message":     map[string]any{"type": "string"},
				},
				"required": []string{"query"},
			},
		},
		{
			Name:        "web_fetch",
			Description: "Fetch a public URL when network access is enabled.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"url":     map[string]any{"type": "string"},
					"message": map[string]any{"type": "string"},
				},
				"required": []string{"url"},
			},
		},
		{
			Name:        "finish",
			Description: "Conclude the current task with a verified summary.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"message": map[string]any{"type": "string"},
				},
				"required": []string{"message"},
			},
		},
		{
			Name:        "ask_user",
			Description: "Ask the user for clarification or approval when blocked.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"message": map[string]any{"type": "string"},
				},
				"required": []string{"message"},
			},
		},
	}
}
