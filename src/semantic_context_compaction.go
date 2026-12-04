// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

var (
	compactFilePathPattern = regexp.MustCompile(`(?i)\b([A-Za-z0-9_./\\-]+\.(?:go|py|rs|ts|tsx|js|jsx|cs|java|kt|cpp|hpp|c|h|json|toml|yaml|yml|md|sql|ps1))\b`)
	compactSymbolPattern   = regexp.MustCompile(`\b(?:func|def|class|struct|interface|trait|fn|type|enum)\s+([A-Za-z_][A-Za-z0-9_]{2,})`)
	compactErrorPattern    = regexp.MustCompile(`(?i)(?:error|fail|panic|exception|traceback|violation|undefined|cannot|exit code [1-9])[^\n]{0,160}`)
)

// compactAgentMessagesSemantic performs Semantic Context Compaction instead of blindly dropping turns:
//  1. Preserves the stable prompt-cacheable prefix (messages[0..1]: system prompt + initial task).
//  2. Compresses older middle turns into a structured semantic digest retaining touched file paths,
//     discovered symbols, compiler/test diagnostics, and diff headers while stripping bulky raw file dumps.
//  3. Preserves the most recent turns verbatim for immediate execution continuity.
func compactAgentMessagesSemantic(messages []OllamaMessage, maxKeep int) []OllamaMessage {
	if maxKeep < 8 {
		maxKeep = 30
	}
	if len(messages) <= maxKeep {
		return messages
	}
	prefixCount := min(2, len(messages))
	tailCount := maxKeep - prefixCount - 1 // leave 1 slot for semantic digest
	if tailCount < 4 {
		tailCount = 4
	}
	middleEnd := len(messages) - tailCount
	if middleEnd <= prefixCount {
		return messages
	}

	middle := messages[prefixCount:middleEnd]
	digest := buildSemanticContextDigest(middle)

	out := make([]OllamaMessage, 0, maxKeep)
	out = append(out, messages[:prefixCount]...)
	if digest != "" {
		out = append(out, OllamaMessage{
			Role:    "user",
			Content: digest,
		})
	}
	out = append(out, messages[middleEnd:]...)
	return out
}

func buildSemanticContextDigest(dropped []OllamaMessage) string {
	if len(dropped) == 0 {
		return ""
	}
	files := map[string]bool{}
	symbols := map[string]bool{}
	diagnostics := []string{}
	diagSeen := map[string]bool{}
	actions := map[string]int{}

	for _, msg := range dropped {
		content := msg.Content
		if strings.HasPrefix(content, "TOOL RESULT for ") {
			firstLine := strings.SplitN(content, "\n", 2)[0]
			act := strings.TrimSuffix(strings.TrimPrefix(firstLine, "TOOL RESULT for "), ":")
			actions[strings.TrimSpace(act)]++
		}
		for _, m := range compactFilePathPattern.FindAllStringSubmatch(content, 24) {
			if len(m) > 1 && len(files) < 40 {
				files[m[1]] = true
			}
		}
		for _, m := range compactSymbolPattern.FindAllStringSubmatch(content, 24) {
			if len(m) > 1 && len(symbols) < 40 {
				symbols[m[1]] = true
			}
		}
		for _, m := range compactErrorPattern.FindAllString(content, 6) {
			line := strings.TrimSpace(m)
			if line != "" && !diagSeen[line] && len(diagnostics) < 12 {
				diagSeen[line] = true
				diagnostics = append(diagnostics, line)
			}
		}
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("[SEMANTIC CONTEXT COMPACTION: %d earlier turns compacted; raw file dumps pruned]\n", len(dropped)))
	if len(actions) > 0 {
		var actParts []string
		for k, v := range actions {
			actParts = append(actParts, fmt.Sprintf("%s×%d", k, v))
		}
		sort.Strings(actParts)
		sb.WriteString("Executed tools: " + strings.Join(actParts, ", ") + "\n")
	}
	if len(files) > 0 {
		var list []string
		for f := range files {
			list = append(list, f)
		}
		sort.Strings(list)
		sb.WriteString("Referenced files: " + strings.Join(list, ", ") + "\n")
	}
	if len(symbols) > 0 {
		var list []string
		for sym := range symbols {
			list = append(list, sym)
		}
		sort.Strings(list)
		sb.WriteString("Observed symbols: " + strings.Join(list, ", ") + "\n")
	}
	if len(diagnostics) > 0 {
		sb.WriteString("Key diagnostics / errors:\n")
		for _, d := range diagnostics {
			sb.WriteString("- " + d + "\n")
		}
	}
	return strings.TrimSpace(sb.String())
}
