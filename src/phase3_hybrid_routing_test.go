// SPDX-License-Identifier: Apache-2.0

package main

import "testing"

func TestPhase3HybridRoutingTier0Tier1Tier2AndCrossVendor(t *testing.T) {
	cfg := defaultConfig()
	cfg.NetworkEnabled = true
	cfg.InferenceProvider = "anthropic"

	// Tier 0: fail-closed on secret / .env
	d0 := ComputeHybridRouteDecision("update key sk-1234567890abcdef12345678", "hard_bug", []string{".env"}, cfg, false)
	if d0.Tier != HybridTier0ConfidentialLocal || !d0.CloudBlocked || d0.EgressBytesAllowed != 0 {
		t.Fatalf("expected Tier 0 fail-closed block, got %+v", d0)
	}

	// Tier 1: zero-fee local for FIM/lint
	d1 := ComputeHybridRouteDecision("run lint check", "lint", []string{"main.go"}, cfg, false)
	if d1.Tier != HybridTier1ZeroFeeLocal || d1.EgressBytesAllowed != 0 {
		t.Fatalf("expected Tier 1 local zero-fee, got %+v", d1)
	}

	// Tier 2: Frontier Architect + Speculative Local Apply (3+ files) + Cross-Vendor Verifier on protected path
	d2 := ComputeHybridRouteDecision(
		"refactor sandbox and governance",
		"complex_refactor",
		[]string{"src/os_sandbox.go", "src/a.go", "src/b.go"},
		cfg,
		false,
	)
	if d2.Tier != HybridTier2FrontierHybrid || !d2.SpeculativeLocalApply || (d2.ExecutorProvider != "ollama" && d2.ExecutorProvider != "computemesh_local") {
		t.Fatalf("expected Tier 2 speculative local apply, got %+v", d2)
	}
	if !d2.AdversarialReviewRequired || d2.VerifierProvider == "" || d2.VerifierProvider == d2.ArchitectProvider {
		t.Fatalf("expected distinct cross-vendor verifier, got %+v", d2)
	}
}
