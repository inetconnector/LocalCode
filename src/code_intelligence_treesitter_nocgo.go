// SPDX-License-Identifier: Apache-2.0
//go:build !cgo

package main

// codeGraphTreeSitterFacts resolves real structural CST facts without CGO:
// Path A: Rust MICA CST engine via Zero-CGO syscall.LazyDLL (`mica_ffi.dll`).
// Path B: 100% standalone Pure-Go CST/AST parser (works even without NomaMica).
func codeGraphTreeSitterFacts(path, content string) (codeGraphSemanticFacts, bool) {
	cst, ok := ParseCSTZeroCGO(path, content)
	if !ok {
		return codeGraphSemanticFacts{}, false
	}
	facts := codeGraphSemanticFacts{
		Identifiers:     make(map[string]bool, len(cst.Identifiers)),
		Imports:         append([]string(nil), cst.Imports...),
		DefinitionLines: make(map[string]int, len(cst.Symbols)),
		Source:          cst.ParserEngine + "/" + cst.Language,
	}
	for _, id := range cst.Identifiers {
		if id != "" && !codeGraphNoiseIdentifier(id) {
			facts.Identifiers[id] = true
		}
	}
	seen := make(map[string]bool, len(cst.Symbols))
	for _, sym := range cst.Symbols {
		if sym.Name == "" || seen[sym.Name] || codeGraphNoiseIdentifier(sym.Name) {
			continue
		}
		seen[sym.Name] = true
		facts.Symbols = append(facts.Symbols, sym.Name)
		facts.DefinitionLines[sym.Name] = sym.StartLine
	}
	if len(facts.Symbols) == 0 && len(facts.Identifiers) == 0 && len(facts.Imports) == 0 {
		return codeGraphSemanticFacts{}, false
	}
	return facts, true
}
