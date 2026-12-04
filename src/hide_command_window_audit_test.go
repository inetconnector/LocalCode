// SPDX-License-Identifier: Apache-2.0

package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestAllWindowsMainExecCommandsHideConsoleWindow enforces that every background
// exec.Command / exec.CommandContext call compiled on Windows hides its console
// window via hideCommandWindow(...) or explicit CREATE_NO_WINDOW + HideWindow.
// Without this, a -H=windowsgui binary flashes transient DOS console windows.
func TestAllWindowsMainExecCommandsHideConsoleWindow(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read source dir: %v", err)
	}

	// Only functions that intentionally open a visible GUI/interactive window,
	// or a factory whose sole caller hides the returned *exec.Cmd immediately.
	allowedVisible := map[string]bool{
		"platform_windows.go:openChromiumApp":         true,
		"platform_windows.go:openInteractiveTerminal": true,
		"mcp.go:newMCPProcess":                        true,
	}

	fset := token.NewFileSet()
	totalChecked := 0

	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") {
			continue
		}
		if strings.HasSuffix(name, "_test.go") || strings.HasSuffix(name, "_other.go") || strings.HasSuffix(name, "_unix.go") {
			continue
		}

		file, parseErr := parser.ParseFile(fset, name, nil, 0)
		if parseErr != nil {
			t.Fatalf("parse %s: %v", name, parseErr)
		}

		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			execCalls := 0
			hideCalls := 0
			hasExplicitNoWindow := false

			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch node := n.(type) {
				case *ast.CallExpr:
					switch fun := node.Fun.(type) {
					case *ast.SelectorExpr:
						if ident, ok := fun.X.(*ast.Ident); ok && ident.Name == "exec" &&
							(fun.Sel.Name == "Command" || fun.Sel.Name == "CommandContext") {
							execCalls++
						}
					case *ast.Ident:
						if fun.Name == "hideCommandWindow" {
							hideCalls++
						}
					}
				case *ast.KeyValueExpr:
					if ident, ok := node.Key.(*ast.Ident); ok && ident.Name == "CreationFlags" {
						if lit, ok := node.Value.(*ast.BasicLit); ok && strings.Contains(strings.ToLower(lit.Value), "0x08000000") {
							hasExplicitNoWindow = true
						}
					}
				}
				return true
			})

			if execCalls == 0 {
				continue
			}
			totalChecked += execCalls
			key := name + ":" + fn.Name.Name
			if allowedVisible[key] {
				continue
			}
			if hideCalls == 0 && !hasExplicitNoWindow {
				pos := fset.Position(fn.Pos())
				t.Errorf("%s:%d (%s) calls exec.Command/CommandContext %d time(s) without hideCommandWindow(cmd) — this flashes a DOS console window in LocalCode.exe",
					filepath.Base(pos.Filename), pos.Line, fn.Name.Name, execCalls)
			}
		}
	}

	if totalChecked == 0 {
		t.Fatal("expected to audit at least one exec.Command call")
	}
}
