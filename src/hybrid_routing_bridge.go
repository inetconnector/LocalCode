// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"regexp"
	"strings"
)

// HybridRoutingTier mirrors AgentOS 3-Tier Meta-Frontier routing directly in LocalCode.
type HybridRoutingTier string

const (
	HybridTier0ConfidentialLocal HybridRoutingTier = "CONFIDENTIAL_LOCAL_ONLY"
	HybridTier1ZeroFeeLocal      HybridRoutingTier = "ZERO_FEE_HIGH_VOLUME"
	HybridTier2FrontierHybrid    HybridRoutingTier = "FRONTIER_HYBRID_ADVERSARIAL"
)

// HybridRouteDecision describes the selected architect, speculative local executor, and cross-vendor verifier.
type HybridRouteDecision struct {
	Tier                      HybridRoutingTier `json:"tier"`
	CloudBlocked              bool              `json:"cloud_blocked"`
	EgressBytesAllowed        int               `json:"egress_bytes_allowed"`
	ArchitectProvider         string            `json:"architect_provider"`
	ExecutorProvider          string            `json:"executor_provider"`
	GeneratorProvider         string            `json:"generator_provider"`
	ExecutionAuthorized       bool              `json:"execution_authorized"`
	DecisionDigest            string            `json:"decision_digest"`
	SpeculativeLocalApply     bool              `json:"speculative_local_apply"`
	AdversarialReviewRequired bool              `json:"adversarial_review_required"`
	VerifierProvider          string            `json:"verifier_provider,omitempty"`
	SecretFindings            []string          `json:"secret_findings,omitempty"`
	ProtectedPaths            []string          `json:"protected_paths,omitempty"`
	ReasonDE                  string            `json:"reason_de"`
	ReasonEN                  string            `json:"reason_en"`
}

func finalizeHybridDecision(d HybridRouteDecision) HybridRouteDecision {
	if d.GeneratorProvider == "" {
		if d.ExecutorProvider == "ollama" {
			d.GeneratorProvider = "local_gpu"
		} else {
			d.GeneratorProvider = d.ExecutorProvider
		}
	}
	d.ExecutionAuthorized = true
	sum := sha256.Sum256([]byte(string(d.Tier) + "|" + d.ArchitectProvider + "|" + d.ExecutorProvider + "|" + d.VerifierProvider))
	d.DecisionDigest = hex.EncodeToString(sum[:])
	return d
}

var (
	hybridSecretKeyRe    = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`)
	hybridAPITokenRe     = regexp.MustCompile(`\b(?:sk-[A-Za-z0-9]{16,}|ghp_[A-Za-z0-9]{20,}|AKIA[0-9A-Z]{16})\b`)
	hybridConfidentialRe = regexp.MustCompile(`(?i)\b(?:CONFIDENTIAL|AIR_GAPPED|NO_CLOUD|ZERO_EGRESS|GDPR_RESTRICTED)\b`)
)

func detectHybridSecretsOrPII(text string, paths []string) []string {
	var hits []string
	if hybridSecretKeyRe.MatchString(text) {
		hits = append(hits, "private_key")
	}
	if hybridAPITokenRe.MatchString(text) {
		hits = append(hits, "api_token")
	}
	if hybridConfidentialRe.MatchString(text) {
		hits = append(hits, "confidential_marker")
	}
	for _, p := range paths {
		base := strings.ToLower(filepath.Base(p))
		if base == ".env" || strings.HasPrefix(base, ".env.") || strings.HasSuffix(base, ".pem") || strings.HasSuffix(base, ".key") {
			hits = append(hits, "sensitive_file:"+base)
		}
	}
	return hits
}

func detectProtectedCorePaths(paths []string) []string {
	markers := []string{"governance", "sandbox", "mica_ffi", "security", "auth", "crypto", "installer"}
	var out []string
	for _, p := range paths {
		low := strings.ToLower(filepath.ToSlash(p))
		for _, m := range markers {
			if strings.Contains(low, m) {
				out = append(out, p)
				break
			}
		}
	}
	return out
}

// ComputeHybridRouteDecision computes deterministic 3-tier routing + speculative local apply + cross-vendor review.
func ComputeHybridRouteDecision(task, taskType string, targetPaths []string, cfg Config, airGapped bool) HybridRouteDecision {
	secrets := detectHybridSecretsOrPII(task, targetPaths)
	protected := detectProtectedCorePaths(targetPaths)
	if airGapped || len(secrets) > 0 || !cfg.NetworkEnabled {
		return finalizeHybridDecision(HybridRouteDecision{
			Tier:                      HybridTier0ConfidentialLocal,
			CloudBlocked:              true,
			EgressBytesAllowed:        0,
			ArchitectProvider:         "ollama",
			ExecutorProvider:          "ollama",
			SpeculativeLocalApply:     true,
			AdversarialReviewRequired: len(protected) > 0,
			VerifierProvider:          "computemesh_local",
			SecretFindings:            secrets,
			ProtectedPaths:            protected,
			ReasonDE:                  "Tier 0 (Zero-Egress): Sensible Daten/Air-Gap erkannt — Cloud fail-closed gesperrt.",
			ReasonEN:                  "Tier 0 (Zero-Egress): sensitive/air-gapped workload detected — cloud egress blocked fail-closed.",
		})
	}

	tt := strings.ToLower(strings.TrimSpace(taskType))
	switch tt {
	case "fim", "lint", "indexing", "formatting", "boilerplate", "search", "triage":
		execProv := "ollama"
		if cfg.ComputeMeshEnabled {
			execProv = "computemesh_local"
		}
		return finalizeHybridDecision(HybridRouteDecision{
			Tier:                  HybridTier1ZeroFeeLocal,
			CloudBlocked:          false,
			EgressBytesAllowed:    0,
			ArchitectProvider:     execProv,
			ExecutorProvider:      execProv,
			SpeculativeLocalApply: true,
			ProtectedPaths:        protected,
			ReasonDE:              "Tier 1 (Zero-Fee Lokal): Routineaufgabe lokal ohne API-Kosten ausgeführt.",
			ReasonEN:              "Tier 1 (Zero-Fee Local): high-volume routine task executed locally at zero API cost.",
		})
	}

	archProv := strings.ToLower(strings.TrimSpace(cfg.InferenceProvider))
	if archProv == "" || archProv == "auto" || archProv == "ollama" {
		archProv = "anthropic"
	}
	useSpeculative := len(targetPaths) >= 3
	execProv := archProv
	if useSpeculative {
		execProv = "ollama"
		if cfg.ComputeMeshEnabled {
			execProv = "computemesh_local"
		}
	}
	needAdv := len(protected) > 0 || tt == "architecture" || tt == "security_audit" || tt == "hard_bug" || tt == "complex_refactor"
	verProv := ""
	if needAdv {
		// Enforce cross-vendor adversarial verification: verifier != generator
		for _, candidate := range []string{"openai", "gemini", "anthropic"} {
			if candidate != archProv {
				verProv = candidate
				break
			}
		}
	}
	return finalizeHybridDecision(HybridRouteDecision{
		Tier:                      HybridTier2FrontierHybrid,
		CloudBlocked:              false,
		EgressBytesAllowed:        32768,
		ArchitectProvider:         archProv,
		ExecutorProvider:          execProv,
		SpeculativeLocalApply:     useSpeculative,
		AdversarialReviewRequired: needAdv,
		VerifierProvider:          verProv,
		ProtectedPaths:            protected,
		ReasonDE:                  "Tier 2 (Frontier Hybrid): Frontier-Architekt mit spekulativer lokaler Ausführung & Cross-Vendor-Prüfung.",
		ReasonEN:                  "Tier 2 (Frontier Hybrid): frontier architect with speculative local apply & cross-vendor review.",
	})
}
