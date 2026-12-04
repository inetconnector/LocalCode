// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// ToolBatchClass classifies an AgentAction for DAG parallel execution.
type ToolBatchClass string

const (
	ToolBatchReadOnly  ToolBatchClass = "READ_ONLY"
	ToolBatchMutating  ToolBatchClass = "MUTATING"
	ToolBatchExclusive ToolBatchClass = "EXCLUSIVE"
)

// ParallelToolBatchResult captures the deterministic output of a single action in a batch.
type ParallelToolBatchResult struct {
	Index    int
	Action   AgentAction
	Result   string
	Done     bool
	Failed   bool
	Class    ToolBatchClass
	Parallel bool
}

// ClassifyToolBatchKind determines whether an action can safely execute concurrently
// with other read-only calls, transactionally on disjoint files, or must run exclusively.
func ClassifyToolBatchKind(a AgentAction) ToolBatchClass {
	switch strings.TrimSpace(a.Action) {
	case "read_file", "read_range", "list_files", "search_text", "search_code",
		"lsp_definition", "lsp_references", "lsp_symbols", "lsp_hover",
		"lsp_diagnostics", "lsp_type_hierarchy", "lsp_inlay_hints", "lsp_semantic_tokens",
		"git_status", "git_diff", "git_log",
		"discover_tool", "code_graph", "noma_code_memory_query", "clean_code_metrics":
		return ToolBatchReadOnly
	case "write_file", "replace_text", "apply_patch",
		"lsp_rename", "lsp_code_action", "lsp_format", "refactor_apply":
		return ToolBatchMutating
	default:
		return ToolBatchExclusive
	}
}

func normalizedActionTargetPath(project string, a AgentAction) string {
	p := strings.TrimSpace(a.Path)
	if p == "" {
		return ""
	}
	return strings.ToLower(filepath.ToSlash(filepath.Clean(normalizeProjectRelativeTarget(project, p))))
}

func fileSHA256IfExists(fullPath string) (string, bool, []byte) {
	data, err := os.ReadFile(fullPath)
	if err != nil {
		return "", false, nil
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), true, data
}

// ExecuteToolActionBatch executes a slice of AgentActions using a safe DAG schedule:
// 1. Consecutive READ_ONLY actions run concurrently in bounded goroutines (max 8) and preserve order.
// 2. Disjoint MUTATING actions capture pre-run SHA-256 snapshots and roll back on conflict/failure.
// 3. Overlapping MUTATING or EXCLUSIVE actions run sequentially in strict order.
func (s *AppState) ExecuteToolActionBatch(ctx context.Context, project string, actions []AgentAction) []ParallelToolBatchResult {
	return executeToolActionBatchWithRunner(ctx, project, actions, func(runCtx context.Context, a AgentAction) (string, bool) {
		return s.handleAgentAction(runCtx, project, a)
	})
}

func isBatchResultFailure(res string) bool {
	if agentToolResultFailed(res) {
		return true
	}
	upper := strings.ToUpper(strings.TrimSpace(res))
	return strings.HasPrefix(upper, "FEHLER:") || strings.HasPrefix(upper, "ERROR:") || strings.HasPrefix(upper, "TOOL-FEHLER:")
}

func executeToolActionBatchWithRunner(
	ctx context.Context,
	project string,
	actions []AgentAction,
	runner func(context.Context, AgentAction) (string, bool),
) []ParallelToolBatchResult {
	if len(actions) == 0 {
		return nil
	}
	out := make([]ParallelToolBatchResult, len(actions))
	i := 0
	for i < len(actions) {
		cls := ClassifyToolBatchKind(actions[i])
		// Group maximal contiguous READ_ONLY runs for parallel execution
		if cls == ToolBatchReadOnly {
			j := i + 1
			for j < len(actions) && ClassifyToolBatchKind(actions[j]) == ToolBatchReadOnly {
				j++
			}
			span := j - i
			if span == 1 {
				res, done := runner(ctx, actions[i])
				out[i] = ParallelToolBatchResult{
					Index:    i,
					Action:   actions[i],
					Result:   res,
					Done:     done,
					Failed:   isBatchResultFailure(res),
					Class:    ToolBatchReadOnly,
					Parallel: false,
				}
			} else {
				const maxWorkers = 8
				sem := make(chan struct{}, maxWorkers)
				var wg sync.WaitGroup
				for k := i; k < j; k++ {
					idx := k
					act := actions[idx]
					wg.Add(1)
					go func() {
						defer wg.Done()
						sem <- struct{}{}
						defer func() { <-sem }()
						res, done := runner(ctx, act)
						out[idx] = ParallelToolBatchResult{
							Index:    idx,
							Action:   act,
							Result:   res,
							Done:     done,
							Failed:   isBatchResultFailure(res),
							Class:    ToolBatchReadOnly,
							Parallel: true,
						}
					}()
				}
				wg.Wait()
			}
			i = j
			continue
		}

		// Group contiguous disjoint MUTATING runs into an atomic transactional batch with SHA-256 snapshots
		if cls == ToolBatchMutating {
			j := i
			seenPaths := map[string]bool{}
			for j < len(actions) && ClassifyToolBatchKind(actions[j]) == ToolBatchMutating {
				tp := normalizedActionTargetPath(project, actions[j])
				if tp == "" || seenPaths[tp] {
					if j == i {
						j++
					}
					break
				}
				seenPaths[tp] = true
				j++
			}
			// Snapshot pre-existing files for transactional rollback
			type snap struct {
				fullPath string
				existed  bool
				data     []byte
				sha256   string
			}
			snaps := make([]snap, 0, j-i)
			for k := i; k < j; k++ {
				tp := normalizedActionTargetPath(project, actions[k])
				if tp != "" {
					if full, err := ensureWithinRoot(project, tp); err == nil {
						h, ok, raw := fileSHA256IfExists(full)
						snaps = append(snaps, snap{fullPath: full, existed: ok, data: raw, sha256: h})
					}
				}
			}
			batchFailed := false
			for k := i; k < j; k++ {
				res, done := runner(ctx, actions[k])
				failed := isBatchResultFailure(res)
				out[k] = ParallelToolBatchResult{
					Index:    k,
					Action:   actions[k],
					Result:   res,
					Done:     done,
					Failed:   failed,
					Class:    ToolBatchMutating,
					Parallel: false,
				}
				if failed && (j-i) > 1 {
					batchFailed = true
					break
				}
			}
			if batchFailed && len(snaps) > 0 {
				for _, sp := range snaps {
					if sp.existed {
						_ = os.WriteFile(sp.fullPath, sp.data, 0o600)
					} else {
						_ = os.Remove(sp.fullPath)
					}
				}
				for k := i; k < j; k++ {
					if out[k].Action.Action == "" {
						out[k] = ParallelToolBatchResult{
							Index:  k,
							Action: actions[k],
							Result: "TRANSACTIONAL_ROLLBACK: batch aborted after earlier mutation failure",
							Failed: true,
							Class:  ToolBatchMutating,
						}
					}
				}
			}
			i = j
			continue
		}

		// Exclusive action
		res, done := runner(ctx, actions[i])
		out[i] = ParallelToolBatchResult{
			Index:    i,
			Action:   actions[i],
			Result:   res,
			Done:     done,
			Failed:   agentToolResultFailed(res),
			Class:    ToolBatchExclusive,
			Parallel: false,
		}
		i++
		if done {
			break
		}
	}
	return out
}

// DrainQueuedReadOnlyBatch pops all leading READ_ONLY tool calls from PendingToolCalls
// so they execute concurrently in the same turn instead of serializing one per turn.
func (s *AppState) DrainQueuedReadOnlyBatch(first ActionPair) []AgentAction {
	batch := []AgentAction{first.Action}
	if ClassifyToolBatchKind(first.Action) != ToolBatchReadOnly {
		return batch
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for len(s.PendingToolCalls) > 0 {
		nextTC := s.PendingToolCalls[0]
		translated, err := agentActionJSONFromToolCall(nextTC)
		if err != nil {
			break
		}
		act, parseErr := parseAgentAction(translated)
		if parseErr != nil || ClassifyToolBatchKind(act) != ToolBatchReadOnly {
			break
		}
		batch = append(batch, act)
		s.PendingToolCalls = s.PendingToolCalls[1:]
	}
	return batch
}

// ActionPair pairs an initial decoded action with its turn metadata.
type ActionPair struct {
	Action AgentAction
}

// FormatParallelBatchResults formats a multi-tool result batch for the model context.
func FormatParallelBatchResults(results []ParallelToolBatchResult, perItemLimit int) string {
	if len(results) == 1 {
		return "TOOL RESULT for " + results[0].Action.Action + ":\n" + truncateText(results[0].Result, perItemLimit)
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("PARALLEL TOOL BATCH RESULTS (%d calls):\n", len(results)))
	for idx, r := range results {
		sb.WriteString(fmt.Sprintf("\n--- [%d/%d] %s", idx+1, len(results), r.Action.Action))
		if strings.TrimSpace(r.Action.Path) != "" {
			sb.WriteString(" (" + r.Action.Path + ")")
		}
		if r.Parallel {
			sb.WriteString(" [parallel]")
		}
		sb.WriteString(" ---\n")
		sb.WriteString(truncateText(r.Result, max(800, perItemLimit/max(1, len(results)))))
	}
	return sb.String()
}
