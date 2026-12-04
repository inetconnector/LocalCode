// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
)

// ZeroCGOCSTSymbol represents a structurally parsed symbol with comment trivia and complexity.
type ZeroCGOCSTSymbol struct {
	Name                string `json:"name"`
	Kind                string `json:"kind"`
	StartLine           int    `json:"start_line"`
	EndLine             int    `json:"end_line"`
	Visibility          string `json:"visibility"`
	Signature           string `json:"signature"`
	DocComment          string `json:"doc_comment"`
	CognitiveComplexity int    `json:"cognitive_complexity"`
	MaxNesting          int    `json:"max_nesting"`
	BodyHash            string `json:"body_hash"`
}

// ZeroCGOCSTComment represents a preserved comment trivia block.
type ZeroCGOCSTComment struct {
	StartLine      int    `json:"start_line"`
	EndLine        int    `json:"end_line"`
	Kind           string `json:"kind"`
	Text           string `json:"text"`
	AttachedSymbol string `json:"attached_symbol"`
}

// ZeroCGOCSTFFIBoundary represents a cross-language FFI, HTTP, or SQL boundary edge.
type ZeroCGOCSTFFIBoundary struct {
	Kind   string `json:"kind"`
	Symbol string `json:"symbol"`
	Target string `json:"target"`
	Line   int    `json:"line"`
}

// ZeroCGOCSTMetrics captures file-level structural metrics.
type ZeroCGOCSTMetrics struct {
	TotalLines               int `json:"total_lines"`
	CodeLines                int `json:"code_lines"`
	CommentLines             int `json:"comment_lines"`
	MaxNesting               int `json:"max_nesting"`
	TotalCognitiveComplexity int `json:"total_cognitive_complexity"`
}

// ZeroCGOCSTResult matches MICA's CstParseResult JSON schema so Path A (mica_ffi.dll)
// and Path B (100% standalone Pure-Go CST) produce identical structured data.
type ZeroCGOCSTResult struct {
	Language      string                  `json:"language"`
	ParserEngine  string                  `json:"parser_engine"`
	Symbols       []ZeroCGOCSTSymbol      `json:"symbols"`
	Imports       []string                `json:"imports"`
	Identifiers   []string                `json:"identifiers"`
	Comments      []ZeroCGOCSTComment     `json:"comments"`
	FFIBoundaries []ZeroCGOCSTFFIBoundary `json:"ffi_boundaries"`
	Metrics       ZeroCGOCSTMetrics       `json:"metrics"`
}

func normalizeZeroCGOLang(pathOrLang string) string {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(pathOrLang), "."))
	if ext == "" {
		ext = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(pathOrLang), "."))
	}
	switch ext {
	case "go":
		return "go"
	case "py", "python":
		return "python"
	case "rs", "rust":
		return "rust"
	case "ts", "tsx", "typescript":
		return "typescript"
	case "js", "jsx", "mjs", "cjs", "javascript":
		return "javascript"
	case "c":
		return "c"
	case "cc", "cpp", "cxx", "h", "hh", "hpp", "c++":
		return "cpp"
	case "cs", "csharp", "c#":
		return "csharp"
	case "java":
		return "java"
	case "kt", "kts", "kotlin":
		return "kotlin"
	case "sql":
		return "sql"
	default:
		return ""
	}
}

// ParseCSTZeroCGO parses source code without CGO:
// Path A: Rust MICA CST engine via Zero-CGO syscall.LazyDLL (`mica_ffi.dll`).
// Path B: 100% standalone Pure-Go CST/AST parser (works even without NomaMica).
func ParseCSTZeroCGO(pathOrLang, source string) (ZeroCGOCSTResult, bool) {
	lang := normalizeZeroCGOLang(pathOrLang)
	if lang == "" {
		return ZeroCGOCSTResult{}, false
	}
	if micaRes, ok := ParseCSTWithMICA(lang, source); ok && micaRes.ParserEngine != "" {
		return micaRes, true
	}
	return ParseCSTPureGo(lang, source)
}

// ParseCSTPureGo provides a zero-CGO, zero-regex, 100% standalone structural CST/AST parser
// across Go, Python, Rust, TypeScript/JavaScript, C/C++, C#, Java, Kotlin, and SQL.
func ParseCSTPureGo(lang, source string) (ZeroCGOCSTResult, bool) {
	lang = normalizeZeroCGOLang(lang)
	if lang == "" {
		return ZeroCGOCSTResult{}, false
	}
	if lang == "go" {
		if goRes, ok := parseGoASTAsCST(source); ok {
			return goRes, true
		}
	}
	return parseLexerCSTPureGo(lang, source), true
}

func cstBodySHA256(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func parseGoASTAsCST(source string) (ZeroCGOCSTResult, bool) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "file.go", source, parser.ParseComments)
	if err != nil || file == nil {
		return ZeroCGOCSTResult{}, false
	}
	lines := strings.Split(strings.ReplaceAll(source, "\r\n", "\n"), "\n")
	res := ZeroCGOCSTResult{
		Language:     "go",
		ParserEngine: "localcode-go-ast-cst-v1",
		Metrics:      ZeroCGOCSTMetrics{TotalLines: len(lines)},
	}
	for _, imp := range file.Imports {
		if imp.Path != nil {
			res.Imports = append(res.Imports, strings.Trim(imp.Path.Value, `"`))
		}
	}
	for _, cg := range file.Comments {
		start := fset.Position(cg.Pos()).Line
		end := fset.Position(cg.End()).Line
		res.Comments = append(res.Comments, ZeroCGOCSTComment{
			StartLine: start,
			EndLine:   end,
			Kind:      "line",
			Text:      strings.TrimSpace(cg.Text()),
		})
		res.Metrics.CommentLines += end - start + 1
	}
	identSeen := map[string]bool{}
	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.Ident:
			if node.Name != "" && len(node.Name) > 1 && !identSeen[node.Name] && len(res.Identifiers) < 400 {
				identSeen[node.Name] = true
				res.Identifiers = append(res.Identifiers, node.Name)
			}
		case *ast.CallExpr:
			if sel, ok := node.Fun.(*ast.SelectorExpr); ok {
				if sel.Sel.Name == "NewLazyDLL" || sel.Sel.Name == "NewProc" {
					if len(node.Args) > 0 {
						if lit, ok := node.Args[0].(*ast.BasicLit); ok {
							sym := strings.Trim(lit.Value, `"`+"`")
							kind := "go_lazyproc"
							if sel.Sel.Name == "NewLazyDLL" {
								kind = "go_lazydll"
							}
							res.FFIBoundaries = append(res.FFIBoundaries, ZeroCGOCSTFFIBoundary{
								Kind:   kind,
								Symbol: sym,
								Target: sym,
								Line:   fset.Position(node.Pos()).Line,
							})
						}
					}
				}
			}
		case *ast.FuncDecl:
			start := fset.Position(node.Pos()).Line
			end := fset.Position(node.End()).Line
			kind := "function"
			if node.Recv != nil {
				kind = "method"
			}
			vis := "private"
			if node.Name.IsExported() {
				vis = "public"
			}
			doc := ""
			if node.Doc != nil {
				doc = strings.TrimSpace(node.Doc.Text())
			}
			cc, mn := goFuncCognitiveComplexity(node.Body)
			bodySlice := sliceLines(lines, start, end)
			sig := ""
			if start-1 >= 0 && start-1 < len(lines) {
				sig = strings.TrimSpace(lines[start-1])
			}
			res.Symbols = append(res.Symbols, ZeroCGOCSTSymbol{
				Name:                node.Name.Name,
				Kind:                kind,
				StartLine:           start,
				EndLine:             end,
				Visibility:          vis,
				Signature:           sig,
				DocComment:          doc,
				CognitiveComplexity: cc,
				MaxNesting:          mn,
				BodyHash:            cstBodySHA256(bodySlice),
			})
			res.Metrics.TotalCognitiveComplexity += cc
			if mn > res.Metrics.MaxNesting {
				res.Metrics.MaxNesting = mn
			}
		case *ast.GenDecl:
			if node.Tok == token.TYPE {
				for _, spec := range node.Specs {
					ts, ok := spec.(*ast.TypeSpec)
					if !ok {
						continue
					}
					start := fset.Position(ts.Pos()).Line
					end := fset.Position(ts.End()).Line
					kind := "type"
					switch ts.Type.(type) {
					case *ast.StructType:
						kind = "struct"
					case *ast.InterfaceType:
						kind = "interface"
					}
					vis := "private"
					if ts.Name.IsExported() {
						vis = "public"
					}
					doc := ""
					if node.Doc != nil {
						doc = strings.TrimSpace(node.Doc.Text())
					}
					bodySlice := sliceLines(lines, start, end)
					res.Symbols = append(res.Symbols, ZeroCGOCSTSymbol{
						Name:       ts.Name.Name,
						Kind:       kind,
						StartLine:  start,
						EndLine:    end,
						Visibility: vis,
						Signature:  strings.TrimSpace(lines[max(0, min(start-1, len(lines)-1))]),
						DocComment: doc,
						BodyHash:   cstBodySHA256(bodySlice),
					})
				}
			}
		}
		return true
	})
	nonEmpty := 0
	for _, l := range lines {
		if strings.TrimSpace(l) != "" {
			nonEmpty++
		}
	}
	if nonEmpty > res.Metrics.CommentLines {
		res.Metrics.CodeLines = nonEmpty - res.Metrics.CommentLines
	}
	return res, true
}

func goFuncCognitiveComplexity(body *ast.BlockStmt) (int, int) {
	if body == nil {
		return 0, 0
	}
	cc := 0
	maxNest := 0
	var walk func(n ast.Node, nest int)
	walk = func(n ast.Node, nest int) {
		if n == nil {
			return
		}
		switch s := n.(type) {
		case *ast.IfStmt:
			cc += 1 + nest
			next := nest + 1
			if next > maxNest {
				maxNest = next
			}
			walk(s.Cond, nest)
			walk(s.Body, next)
			if s.Else != nil {
				cc++
				walk(s.Else, next)
			}
			return
		case *ast.ForStmt:
			cc += 1 + nest
			next := nest + 1
			if next > maxNest {
				maxNest = next
			}
			walk(s.Body, next)
			return
		case *ast.RangeStmt:
			cc += 1 + nest
			next := nest + 1
			if next > maxNest {
				maxNest = next
			}
			walk(s.Body, next)
			return
		case *ast.SwitchStmt:
			cc += 1 + nest
			next := nest + 1
			if next > maxNest {
				maxNest = next
			}
			walk(s.Body, next)
			return
		case *ast.TypeSwitchStmt:
			cc += 1 + nest
			next := nest + 1
			if next > maxNest {
				maxNest = next
			}
			walk(s.Body, next)
			return
		case *ast.SelectStmt:
			cc += 1 + nest
			next := nest + 1
			if next > maxNest {
				maxNest = next
			}
			walk(s.Body, next)
			return
		case *ast.BinaryExpr:
			if s.Op == token.LAND || s.Op == token.LOR {
				cc++
			}
		}
		ast.Inspect(n, func(child ast.Node) bool {
			if child == nil || child == n {
				return true
			}
			switch child.(type) {
			case *ast.IfStmt, *ast.ForStmt, *ast.RangeStmt, *ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.SelectStmt:
				walk(child, nest)
				return false
			case *ast.BinaryExpr:
				be := child.(*ast.BinaryExpr)
				if be.Op == token.LAND || be.Op == token.LOR {
					cc++
				}
			}
			return true
		})
	}
	for _, stmt := range body.List {
		walk(stmt, 0)
	}
	return cc, maxNest
}

func sliceLines(lines []string, start1, end1 int) string {
	if len(lines) == 0 {
		return ""
	}
	s := max(0, start1-1)
	e := min(len(lines), max(s+1, end1))
	return strings.Join(lines[s:e], "\n")
}

type pureGoTok struct {
	kind   string // ident, string, symbol
	text   string
	line   int
	indent int
}

func tokenizePureGoCST(lang, source string) ([]pureGoTok, []ZeroCGOCSTComment) {
	runes := []rune(source)
	n := len(runes)
	i := 0
	line := 1
	indent := 0
	atStart := true
	useHash := lang == "python"
	useDash := lang == "sql"
	useSlash := !useHash && !useDash
	var toks []pureGoTok
	var comments []ZeroCGOCSTComment

	for i < n {
		c := runes[i]
		if c == '\r' {
			i++
			continue
		}
		if c == '\n' {
			line++
			indent = 0
			atStart = true
			i++
			continue
		}
		if c == ' ' || c == '\t' {
			if atStart {
				if c == '\t' {
					indent += 4
				} else {
					indent++
				}
			}
			i++
			continue
		}
		if useHash && c == '#' {
			start := line
			var sb strings.Builder
			for i < n && runes[i] != '\n' {
				sb.WriteRune(runes[i])
				i++
			}
			comments = append(comments, ZeroCGOCSTComment{StartLine: start, EndLine: start, Kind: "line", Text: strings.TrimSpace(sb.String())})
			atStart = false
			continue
		}
		if useDash && c == '-' && i+1 < n && runes[i+1] == '-' {
			start := line
			var sb strings.Builder
			for i < n && runes[i] != '\n' {
				sb.WriteRune(runes[i])
				i++
			}
			comments = append(comments, ZeroCGOCSTComment{StartLine: start, EndLine: start, Kind: "line", Text: strings.TrimSpace(sb.String())})
			atStart = false
			continue
		}
		if useSlash && c == '/' && i+1 < n && runes[i+1] == '/' {
			start := line
			var sb strings.Builder
			for i < n && runes[i] != '\n' {
				sb.WriteRune(runes[i])
				i++
			}
			txt := strings.TrimSpace(sb.String())
			kind := "line"
			if strings.HasPrefix(txt, "///") || strings.HasPrefix(txt, "//!") {
				kind = "doc"
			}
			comments = append(comments, ZeroCGOCSTComment{StartLine: start, EndLine: start, Kind: kind, Text: txt})
			atStart = false
			continue
		}
		if (useSlash || useDash) && c == '/' && i+1 < n && runes[i+1] == '*' {
			start := line
			var sb strings.Builder
			sb.WriteString("/*")
			i += 2
			for i < n {
				if runes[i] == '*' && i+1 < n && runes[i+1] == '/' {
					sb.WriteString("*/")
					i += 2
					break
				}
				if runes[i] == '\n' {
					line++
				}
				sb.WriteRune(runes[i])
				i++
			}
			txt := strings.TrimSpace(sb.String())
			kind := "block"
			if strings.HasPrefix(txt, "/**") {
				kind = "doc"
			}
			comments = append(comments, ZeroCGOCSTComment{StartLine: start, EndLine: line, Kind: kind, Text: txt})
			atStart = false
			continue
		}
		if c == '"' || c == '\'' || (c == '`' && (lang == "typescript" || lang == "javascript")) {
			q := c
			start := line
			var sb strings.Builder
			sb.WriteRune(q)
			i++
			for i < n {
				ch := runes[i]
				sb.WriteRune(ch)
				i++
				if ch == '\\' && q != '`' && i < n {
					sb.WriteRune(runes[i])
					if runes[i] == '\n' {
						line++
					}
					i++
					continue
				}
				if ch == '\n' {
					line++
					if q != '`' {
						break
					}
				}
				if ch == q {
					break
				}
			}
			toks = append(toks, pureGoTok{kind: "string", text: sb.String(), line: start, indent: indent})
			atStart = false
			continue
		}
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || c == '$' {
			start := line
			var sb strings.Builder
			for i < n && ((runes[i] >= 'a' && runes[i] <= 'z') || (runes[i] >= 'A' && runes[i] <= 'Z') || (runes[i] >= '0' && runes[i] <= '9') || runes[i] == '_' || runes[i] == '$') {
				sb.WriteRune(runes[i])
				i++
			}
			toks = append(toks, pureGoTok{kind: "ident", text: sb.String(), line: start, indent: indent})
			atStart = false
			continue
		}
		if i+1 < n {
			two := string([]rune{c, runes[i+1]})
			if two == "&&" || two == "||" || two == "=>" || two == "->" || two == "::" {
				toks = append(toks, pureGoTok{kind: "symbol", text: two, line: line, indent: indent})
				i += 2
				atStart = false
				continue
			}
		}
		toks = append(toks, pureGoTok{kind: "symbol", text: string(c), line: line, indent: indent})
		i++
		atStart = false
	}
	return toks, comments
}

func parseLexerCSTPureGo(lang, source string) ZeroCGOCSTResult {
	lines := strings.Split(strings.ReplaceAll(source, "\r\n", "\n"), "\n")
	toks, comments := tokenizePureGoCST(lang, source)
	res := ZeroCGOCSTResult{
		Language:     lang,
		ParserEngine: "localcode-purego-cst-v1",
		Comments:     comments,
		Metrics:      ZeroCGOCSTMetrics{TotalLines: len(lines)},
	}
	byLine := map[int][]pureGoTok{}
	var lineOrder []int
	identSeen := map[string]bool{}
	importSeen := map[string]bool{}
	for _, t := range toks {
		if t.kind == "ident" && len(t.text) > 1 && !codeGraphNoiseIdentifier(t.text) && !identSeen[t.text] && len(res.Identifiers) < 400 {
			identSeen[t.text] = true
			res.Identifiers = append(res.Identifiers, t.text)
		}
		if _, exists := byLine[t.line]; !exists {
			lineOrder = append(lineOrder, t.line)
		}
		byLine[t.line] = append(byLine[t.line], t)
	}
	pendingNoMangle := false
	pendingDll := ""
	for _, ln := range lineOrder {
		lt := byLine[ln]
		if len(lt) == 0 {
			continue
		}
		raw := ""
		if ln-1 >= 0 && ln-1 < len(lines) {
			raw = strings.TrimSpace(lines[ln-1])
		}
		if strings.Contains(raw, "no_mangle") {
			pendingNoMangle = true
		}
		if strings.Contains(raw, "DllImport") {
			for _, t := range lt {
				if t.kind == "string" {
					pendingDll = strings.Trim(t.text, `"'`)
					break
				}
			}
		}
		firstLower := strings.ToLower(lt[0].text)
		if (firstLower == "import" || firstLower == "from" || firstLower == "use" || firstLower == "using") && len(lt) >= 2 {
			imp := strings.Trim(lt[1].text, `"'<>`)
			if imp != "" && imp != "(" && !importSeen[imp] {
				importSeen[imp] = true
				res.Imports = append(res.Imports, imp)
			}
		}
		var symName, symKind, symVis string
		switch lang {
		case "python":
			idx := 0
			if lt[0].text == "async" && len(lt) > 2 {
				idx = 1
			}
			if idx+1 < len(lt) && (lt[idx].text == "def" || lt[idx].text == "class") {
				symName = lt[idx+1].text
				symKind = "function"
				if lt[idx].text == "class" {
					symKind = "class"
				} else if lt[idx].indent > 0 {
					symKind = "method"
				}
				symVis = "public"
				if strings.HasPrefix(symName, "_") {
					symVis = "private"
				}
			}
		case "rust":
			symVis = "private"
			isExtern := false
			for pos, t := range lt {
				if t.text == "pub" {
					symVis = "public"
				}
				if t.text == "extern" {
					isExtern = true
				}
				if (t.text == "fn" || t.text == "struct" || t.text == "enum" || t.text == "trait" || t.text == "type" || t.text == "mod") && pos+1 < len(lt) {
					symName = lt[pos+1].text
					symKind = t.text
					if symKind == "fn" {
						symKind = "function"
						if isExtern || pendingNoMangle {
							res.FFIBoundaries = append(res.FFIBoundaries, ZeroCGOCSTFFIBoundary{Kind: "rust_extern_c", Symbol: symName, Target: "cdylib", Line: ln})
							pendingNoMangle = false
						}
					}
					break
				}
			}
		case "typescript", "javascript":
			symVis = "private"
			for pos, t := range lt {
				if t.text == "export" {
					symVis = "public"
				}
				if (t.text == "function" || t.text == "class" || t.text == "interface" || t.text == "type" || t.text == "enum") && pos+1 < len(lt) {
					symName = lt[pos+1].text
					symKind = t.text
					break
				}
			}
		case "sql":
			if len(lt) >= 3 && firstLower == "create" {
				sec := strings.ToLower(lt[1].text)
				if sec == "table" || sec == "view" || sec == "function" || sec == "procedure" {
					symName = strings.Trim(lt[2].text, `"'`+"`")
					symKind = sec
					symVis = "public"
					res.FFIBoundaries = append(res.FFIBoundaries, ZeroCGOCSTFFIBoundary{Kind: "sql_" + sec, Symbol: symName, Target: sec, Line: ln})
				}
			}
		default:
			symVis = "private"
			for pos, t := range lt {
				if t.text == "public" {
					symVis = "public"
				}
				if (t.text == "class" || t.text == "interface" || t.text == "struct" || t.text == "enum" || t.text == "record" || t.text == "fun") && pos+1 < len(lt) {
					symName = lt[pos+1].text
					symKind = t.text
					if symKind == "fun" {
						symKind = "function"
					}
					break
				}
			}
			if symName == "" {
				for pos := 1; pos < len(lt); pos++ {
					if lt[pos].text == "(" && lt[pos-1].kind == "ident" && !codeGraphNoiseIdentifier(lt[pos-1].text) {
						symName = lt[pos-1].text
						symKind = "function"
						if pendingDll != "" {
							res.FFIBoundaries = append(res.FFIBoundaries, ZeroCGOCSTFFIBoundary{Kind: "csharp_dllimport", Symbol: symName, Target: pendingDll, Line: ln})
							pendingDll = ""
						}
						break
					}
				}
			}
		}
		if symName != "" {
			endLine := ln
			if lang == "python" {
				endLine = findPyBlockEnd(lines, ln)
			} else {
				endLine = findBraceBlockEnd(lines, ln)
			}
			doc := attachLeadingComment(res.Comments, ln, symName)
			cc, mn := computePureGoComplexity(lang, toks, ln, endLine)
			res.Symbols = append(res.Symbols, ZeroCGOCSTSymbol{
				Name:                symName,
				Kind:                symKind,
				StartLine:           ln,
				EndLine:             endLine,
				Visibility:          symVis,
				Signature:           truncateText(raw, 200),
				DocComment:          doc,
				CognitiveComplexity: cc,
				MaxNesting:          mn,
				BodyHash:            cstBodySHA256(sliceLines(lines, ln, endLine)),
			})
			res.Metrics.TotalCognitiveComplexity += cc
			if mn > res.Metrics.MaxNesting {
				res.Metrics.MaxNesting = mn
			}
		}
	}
	for _, c := range res.Comments {
		res.Metrics.CommentLines += c.EndLine - c.StartLine + 1
	}
	nonEmpty := 0
	for _, l := range lines {
		if strings.TrimSpace(l) != "" {
			nonEmpty++
		}
	}
	if nonEmpty > res.Metrics.CommentLines {
		res.Metrics.CodeLines = nonEmpty - res.Metrics.CommentLines
	}
	return res
}

func findPyBlockEnd(lines []string, start1 int) int {
	if start1 <= 0 || start1 > len(lines) {
		return start1
	}
	base := countIndent(lines[start1-1])
	end := start1
	for i := start1; i < len(lines); i++ {
		tr := strings.TrimSpace(lines[i])
		if tr == "" || strings.HasPrefix(tr, "#") {
			continue
		}
		if countIndent(lines[i]) <= base {
			break
		}
		end = i + 1
	}
	return end
}

func findBraceBlockEnd(lines []string, start1 int) int {
	depth := 0
	saw := false
	for i := max(0, start1-1); i < len(lines); i++ {
		for _, ch := range lines[i] {
			if ch == '{' {
				depth++
				saw = true
			} else if ch == '}' {
				depth--
				if saw && depth <= 0 {
					return i + 1
				}
			}
		}
		if !saw && strings.HasSuffix(strings.TrimSpace(lines[i]), ";") {
			return i + 1
		}
	}
	return max(start1, len(lines))
}

func countIndent(s string) int {
	n := 0
	for _, ch := range s {
		if ch == ' ' {
			n++
		} else if ch == '\t' {
			n += 4
		} else {
			break
		}
	}
	return n
}

func attachLeadingComment(comments []ZeroCGOCSTComment, symLine int, symName string) string {
	var parts []string
	expected := symLine - 1
	for i := len(comments) - 1; i >= 0; i-- {
		if comments[i].EndLine == expected || comments[i].EndLine+1 == expected {
			if comments[i].AttachedSymbol == "" {
				comments[i].AttachedSymbol = symName
			}
			parts = append([]string{comments[i].Text}, parts...)
			expected = comments[i].StartLine - 1
		} else if comments[i].EndLine < expected-1 {
			break
		}
	}
	return strings.Join(parts, "\n")
}

func computePureGoComplexity(lang string, toks []pureGoTok, startLine, endLine int) (int, int) {
	cc := 0
	nest := 0
	maxNest := 0
	var braceCtrl []bool
	prevBool := ""
	baseIndent := -1
	for _, t := range toks {
		if t.line < startLine || t.line > endLine || t.kind == "string" {
			continue
		}
		if lang == "python" {
			if baseIndent < 0 {
				baseIndent = t.indent
			}
			eff := 0
			if t.indent > baseIndent {
				eff = (t.indent-baseIndent)/4 - 1
				if eff < 0 {
					eff = 0
				}
			}
			if eff > maxNest {
				maxNest = eff
			}
			switch t.text {
			case "if", "for", "while", "try", "with", "match":
				cc += 1 + eff
			case "elif", "except":
				cc++
			case "and", "or":
				if prevBool != t.text {
					cc++
					prevBool = t.text
				}
			}
			continue
		}
		switch t.text {
		case "{":
			braceCtrl = append(braceCtrl, false)
		case "}":
			if len(braceCtrl) > 0 {
				if braceCtrl[len(braceCtrl)-1] && nest > 0 {
					nest--
				}
				braceCtrl = braceCtrl[:len(braceCtrl)-1]
			}
			prevBool = ""
		case "if", "for", "while", "switch", "match", "catch", "select", "loop":
			cc += 1 + nest
			nest++
			if nest > maxNest {
				maxNest = nest
			}
			if len(braceCtrl) > 0 {
				braceCtrl[len(braceCtrl)-1] = true
			}
			prevBool = ""
		case "else":
			cc++
		case "&&", "||":
			if prevBool != t.text {
				cc++
				prevBool = t.text
			}
		}
	}
	return cc, maxNest
}
