// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// SwarmWorkPackage defines an isolated, file-disjoint task for a write-capable Builder worker.
type SwarmWorkPackage struct {
	TaskID      string   `json:"task_id"`
	Role        string   `json:"role"` // builder, verifier, integrator
	Goal        string   `json:"goal"`
	OwnedPaths  []string `json:"owned_paths"`
	TokenBudget int      `json:"token_budget,omitempty"`
}

// SwarmWorkerOutcome records the execution, verification, and integration status of a work package.
type SwarmWorkerOutcome struct {
	TaskID         string             `json:"task_id"`
	BranchName     string             `json:"branch_name,omitempty"`
	CommitSHA      string             `json:"commit_sha,omitempty"`
	ChangedFiles   []string           `json:"changed_files,omitempty"`
	Verified       bool               `json:"verified"`
	VerifyDetail   string             `json:"verify_detail,omitempty"`
	Integrated     bool               `json:"integrated"`
	Integration    *IntegrationResult `json:"integration,omitempty"`
	Error          string             `json:"error,omitempty"`
	DurationMillis int64              `json:"duration_ms"`
}

// SwarmMissionReport summarizes a complete write-capable worktree swarm run.
type SwarmMissionReport struct {
	MissionID         string               `json:"mission_id"`
	TargetBranch      string               `json:"target_branch"`
	InferenceSlots    int                  `json:"inference_slots"`
	BuildSlots        int                  `json:"build_slots"`
	Outcomes          []SwarmWorkerOutcome `json:"outcomes"`
	PostMergeVerified bool                 `json:"post_merge_verified"`
	PostMergeDetail   string               `json:"post_merge_detail,omitempty"`
	AllSucceeded      bool                 `json:"all_succeeded"`
}

// SwarmBuilderFunc executes builder work inside the isolated worktree directory.
type SwarmBuilderFunc func(ctx context.Context, pkg SwarmWorkPackage, worktreePath string) error

// SwarmVerifyFunc runs real build/test/coverage verification inside a worktree or the integrated repo.
type SwarmVerifyFunc func(ctx context.Context, repoPath string) (bool, string)

// ValidateDisjointWorkPackages guarantees no two concurrent write-capable builders claim overlapping files.
func ValidateDisjointWorkPackages(packages []SwarmWorkPackage) error {
	owner := map[string]string{}
	for _, pkg := range packages {
		if strings.TrimSpace(pkg.TaskID) == "" {
			return fmt.Errorf("work package missing task_id")
		}
		for _, p := range pkg.OwnedPaths {
			norm := strings.ToLower(filepath.ToSlash(filepath.Clean(strings.TrimSpace(p))))
			if norm == "" || norm == "." {
				continue
			}
			if prev, exists := owner[norm]; exists && prev != pkg.TaskID {
				return fmt.Errorf("file ownership overlap on %q between tasks %q and %q", norm, prev, pkg.TaskID)
			}
			owner[norm] = pkg.TaskID
		}
	}
	return nil
}

func checkOwnedScopeViolations(ownedPaths []string, changedFiles []string) []string {
	if len(ownedPaths) == 0 {
		return nil
	}
	allowed := make([]string, 0, len(ownedPaths))
	for _, p := range ownedPaths {
		norm := strings.ToLower(filepath.ToSlash(filepath.Clean(strings.TrimSpace(p))))
		if norm != "" && norm != "." {
			allowed = append(allowed, norm)
		}
	}
	var violations []string
	for _, cf := range changedFiles {
		ncf := strings.ToLower(filepath.ToSlash(filepath.Clean(cf)))
		ok := false
		for _, a := range allowed {
			if ncf == a || strings.HasPrefix(ncf, strings.TrimSuffix(a, "/")+"/") {
				ok = true
				break
			}
		}
		if !ok {
			violations = append(violations, cf)
		}
	}
	return violations
}

// RunWriteCapableWorktreeSwarm executes N parallel write-capable Builder workers in isolated Git worktrees,
// verifies each worktree independently, merges verified branches via --no-ff 3-way integration,
// runs post-merge regression verification, and guarantees deterministic worktree cleanup.
func RunWriteCapableWorktreeSwarm(
	ctx context.Context,
	project string,
	missionID string,
	targetBranch string,
	packages []SwarmWorkPackage,
	cfg Config,
	builder SwarmBuilderFunc,
	verifier SwarmVerifyFunc,
) (*SwarmMissionReport, error) {
	if err := ValidateDisjointWorkPackages(packages); err != nil {
		return nil, err
	}
	if builder == nil {
		return nil, fmt.Errorf("builder callback is required")
	}
	limits := adaptiveParallelResourceLimits(cfg, len(packages))
	report := &SwarmMissionReport{
		MissionID:      missionID,
		TargetBranch:   targetBranch,
		InferenceSlots: limits.ModelInference,
		BuildSlots:     limits.Build,
		Outcomes:       make([]SwarmWorkerOutcome, len(packages)),
	}

	type builtWorktree struct {
		idx int
		wt  *AgentWorktreeWorkspace
	}
	readyToMerge := make([]builtWorktree, 0, len(packages))
	var readyMu sync.Mutex

	// Bounded concurrency semaphore driven by scheduler limits (parallel inference + build slots)
	workerSem := make(chan struct{}, max(1, min(len(packages), max(limits.ModelInference, limits.Build))))
	var wg sync.WaitGroup

	for i, pkg := range packages {
		idx := i
		wp := pkg
		wg.Add(1)
		go func() {
			defer wg.Done()
			started := time.Now()
			outcome := SwarmWorkerOutcome{TaskID: wp.TaskID}
			workerSem <- struct{}{}
			defer func() {
				<-workerSem
				outcome.DurationMillis = time.Since(started).Milliseconds()
				report.Outcomes[idx] = outcome
			}()

			wt, err := CreateAgentWorktree(ctx, project, missionID, wp.TaskID, "", cfg)
			if err != nil {
				outcome.Error = fmt.Sprintf("worktree creation failed: %v", err)
				return
			}
			outcome.BranchName = wt.BranchName

			if err := builder(ctx, wp, wt.WorktreePath); err != nil {
				outcome.Error = fmt.Sprintf("builder execution failed: %v", err)
				_ = CleanupAgentWorktree(ctx, wt, true, cfg)
				return
			}

			commitSHA, changed, err := CommitAgentWorktreeChanges(ctx, wt, fmt.Sprintf("swarm(%s): %s", wp.TaskID, wp.Goal), cfg)
			if err != nil {
				outcome.Error = fmt.Sprintf("worktree commit failed: %v", err)
				_ = CleanupAgentWorktree(ctx, wt, true, cfg)
				return
			}
			outcome.CommitSHA = commitSHA
			outcome.ChangedFiles = changed

			if violations := checkOwnedScopeViolations(wp.OwnedPaths, changed); len(violations) > 0 {
				outcome.Error = fmt.Sprintf("scope violation: modified files outside owned paths: %s", strings.Join(violations, ", "))
				_ = CleanupAgentWorktree(ctx, wt, true, cfg)
				return
			}

			if verifier != nil {
				ok, detail := verifier(ctx, wt.WorktreePath)
				outcome.Verified = ok
				outcome.VerifyDetail = detail
				if !ok {
					outcome.Error = "worktree verification failed: " + detail
					_ = CleanupAgentWorktree(ctx, wt, true, cfg)
					return
				}
			} else {
				outcome.Verified = true
			}

			readyMu.Lock()
			readyToMerge = append(readyToMerge, builtWorktree{idx: idx, wt: wt})
			readyMu.Unlock()
		}()
	}
	wg.Wait()

	// Exclusive Integrator Stage: merge verified worktrees in deterministic package index order
	allOK := len(readyToMerge) == len(packages)
	// Sort readyToMerge by idx
	for a := 0; a < len(readyToMerge); a++ {
		for b := a + 1; b < len(readyToMerge); b++ {
			if readyToMerge[b].idx < readyToMerge[a].idx {
				readyToMerge[a], readyToMerge[b] = readyToMerge[b], readyToMerge[a]
			}
		}
	}
	for _, item := range readyToMerge {
		res, err := IntegrateBuilderWorktree(ctx, item.wt, targetBranch, cfg)
		_ = CleanupAgentWorktree(ctx, item.wt, true, cfg)
		if err != nil || res == nil || res.Status != IntegrationSuccess {
			allOK = false
			report.Outcomes[item.idx].Integration = res
			if err != nil {
				report.Outcomes[item.idx].Error = fmt.Sprintf("integration failed: %v", err)
			} else {
				report.Outcomes[item.idx].Error = "integration did not succeed"
			}
			continue
		}
		report.Outcomes[item.idx].Integrated = true
		report.Outcomes[item.idx].Integration = res
	}

	// Post-merge regression verification on target repo
	if verifier != nil && allOK {
		ok, detail := verifier(ctx, project)
		report.PostMergeVerified = ok
		report.PostMergeDetail = detail
		if !ok {
			allOK = false
		}
	} else {
		report.PostMergeVerified = allOK
	}
	report.AllSucceeded = allOK
	return report, nil
}
