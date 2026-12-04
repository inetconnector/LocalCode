// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func initTempGitRepoForSwarm(t *testing.T) (string, string, Config) {
	t.Helper()
	repo := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	run("init")
	run("config", "user.email", "swarm-test@localcode.local")
	run("config", "user.name", "LocalCode Swarm Test")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("# Swarm Repo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", "-A")
	run("commit", "-m", "initial commit")
	cmd := exec.Command("git", "branch", "--show-current")
	cmd.Dir = repo
	bOut, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err)
	}
	branch := strings.TrimSpace(string(bOut))
	cfg := defaultConfig()
	cfg.InferenceProvider = "anthropic"
	return repo, branch, cfg
}

func TestPhase2WriteCapableWorktreeSwarmParallelBuildVerifyAndMerge(t *testing.T) {
	repo, branch, cfg := initTempGitRepoForSwarm(t)
	// Verify multi-slot parallel inference scaling
	limits := adaptiveParallelResourceLimits(cfg, 4)
	if limits.ModelInference < 4 || limits.Build < 2 {
		t.Fatalf("expected multi-slot parallel limits, got %+v", limits)
	}

	packages := []SwarmWorkPackage{
		{TaskID: "builder-alpha", Role: "builder", Goal: "create alpha.txt", OwnedPaths: []string{"alpha.txt"}},
		{TaskID: "builder-beta", Role: "builder", Goal: "create beta.txt", OwnedPaths: []string{"beta.txt"}},
	}

	report, err := RunWriteCapableWorktreeSwarm(
		context.Background(),
		repo,
		"mission-p2-ok",
		branch,
		packages,
		cfg,
		func(ctx context.Context, pkg SwarmWorkPackage, wtPath string) error {
			return os.WriteFile(filepath.Join(wtPath, pkg.OwnedPaths[0]), []byte("built by "+pkg.TaskID+"\n"), 0o600)
		},
		func(ctx context.Context, dir string) (bool, string) {
			return true, "verified ok"
		},
	)
	if err != nil {
		t.Fatalf("swarm failed: %v", err)
	}
	if !report.AllSucceeded || !report.PostMergeVerified {
		t.Fatalf("expected full swarm success, got %+v", report)
	}
	for _, f := range []string{"alpha.txt", "beta.txt"} {
		data, readErr := os.ReadFile(filepath.Join(repo, f))
		if readErr != nil || !strings.Contains(string(data), "built by") {
			t.Fatalf("expected integrated file %s in main repo, err=%v content=%q", f, readErr, string(data))
		}
	}
}

func TestPhase2WriteSwarmRejectsOverlapAndBlocksFailedVerifier(t *testing.T) {
	if err := ValidateDisjointWorkPackages([]SwarmWorkPackage{
		{TaskID: "t1", OwnedPaths: []string{"src/shared.go"}},
		{TaskID: "t2", OwnedPaths: []string{"src/shared.go"}},
	}); err == nil {
		t.Fatalf("expected overlap validation error")
	}

	repo, branch, cfg := initTempGitRepoForSwarm(t)
	packages := []SwarmWorkPackage{
		{TaskID: "builder-bad", Role: "builder", Goal: "broken edit", OwnedPaths: []string{"broken.txt"}},
	}
	report, err := RunWriteCapableWorktreeSwarm(
		context.Background(),
		repo,
		"mission-p2-fail",
		branch,
		packages,
		cfg,
		func(ctx context.Context, pkg SwarmWorkPackage, wtPath string) error {
			return os.WriteFile(filepath.Join(wtPath, "broken.txt"), []byte("bad"), 0o600)
		},
		func(ctx context.Context, dir string) (bool, string) {
			return false, "unit tests failed"
		},
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if report.AllSucceeded || report.Outcomes[0].Integrated {
		t.Fatalf("expected failed verifier to block integration: %+v", report)
	}
	if _, statErr := os.Stat(filepath.Join(repo, "broken.txt")); statErr == nil {
		t.Fatalf("broken.txt must NOT be merged into main repo when verifier fails")
	}
}
