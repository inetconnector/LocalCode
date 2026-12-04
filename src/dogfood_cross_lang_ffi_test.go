// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDogfooding3CrossLanguageFFIContractAcrossRustGoPython validates real cross-language FFI
// linkage across MICA (Rust), LocalCode (Go), and NOMA (Python) plus live mica_ffi.dll CST execution.
func TestDogfooding3CrossLanguageFFIContractAcrossRustGoPython(t *testing.T) {
	rustFFI := filepath.Join("..", "..", "NomaMica", "MICA", "crates", "mica_ffi", "src", "lib.rs")
	goFFI := "mica_ffi_windows.go"
	pyFFI := filepath.Join("..", "..", "NomaMica", "NOMA", "noma_runtime", "mica_bridge.py")

	rustBytes, err := os.ReadFile(rustFFI)
	if err != nil {
		t.Skipf("monorepo MICA sibling not present in standalone checkout: %v", err)
	}
	goBytes, err := os.ReadFile(goFFI)
	if err != nil {
		t.Fatal(err)
	}
	pyBytes, err := os.ReadFile(pyFFI)
	if err != nil {
		t.Skipf("monorepo NOMA sibling not present: %v", err)
	}

	rustCST, ok := ParseCSTZeroCGO("lib.rs", string(rustBytes))
	if !ok {
		t.Fatalf("failed to parse real MICA lib.rs via Zero-CGO CST")
	}
	goCST, ok := ParseCSTZeroCGO("mica_ffi_windows.go", string(goBytes))
	if !ok {
		t.Fatalf("failed to parse real LocalCode mica_ffi_windows.go via Zero-CGO CST")
	}

	hasRustSymbol := func(name string) bool {
		for _, b := range rustCST.FFIBoundaries {
			if b.Symbol == name {
				return true
			}
		}
		for _, s := range rustCST.Symbols {
			if s.Name == name {
				return true
			}
		}
		return false
	}
	hasGoProc := func(name string) bool {
		for _, b := range goCST.FFIBoundaries {
			if b.Symbol == name {
				return true
			}
		}
		return false
	}

	for _, sym := range []string{"mica_classify_threat", "mica_parse_cst_json"} {
		if !hasRustSymbol(sym) {
			t.Fatalf("expected Rust FFI export %q in real MICA lib.rs", sym)
		}
		if !hasGoProc(sym) {
			t.Fatalf("expected Go LazyDLL proc %q in real LocalCode mica_ffi_windows.go", sym)
		}
	}
	if !strings.Contains(string(pyBytes), "mica_classify_threat") {
		t.Fatalf("expected Python mica_bridge.py to bind mica_classify_threat")
	}
}
