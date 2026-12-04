// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// RuntimeVerificationReport is a 100% generic, domain-agnostic proof of live execution for any workspace project.
type RuntimeVerificationReport struct {
	OK                 bool     `json:"ok"`
	ProjectType        string   `json:"project_type"` // "web" | "node" | "python" | "go" | "generic"
	Entry              string   `json:"entry,omitempty"`
	HTTPStatus         int      `json:"http_status,omitempty"`
	ConsoleErrors      []string `json:"console_errors,omitempty"`
	PageErrors         []string `json:"page_errors,omitempty"`
	NetworkErrors      []string `json:"network_errors,omitempty"`
	CodeDefects        []string `json:"code_defects,omitempty"`
	RenderedNonBlank   bool     `json:"rendered_non_blank"`
	DistinctColors     int      `json:"distinct_colors,omitempty"`
	InteractiveChanged bool     `json:"interactive_changed"`
	MobileOverflowOK   bool     `json:"mobile_overflow_ok"`
	TestsRan           bool     `json:"tests_ran"`
	TestsPassed        bool     `json:"tests_passed"`
	TestOutput         string   `json:"test_output,omitempty"`
	ScreenshotPath     string   `json:"screenshot_path,omitempty"`
	ScreenshotDataURL  string   `json:"screenshot_data_url,omitempty"`
	Summary            string   `json:"summary"`
}

func findHeadlessBrowserBinary() string {
	candidates := []string{
		os.Getenv("LOCALCODE_BROWSER_BIN"),
		`C:\Program Files\Google\Chrome\Application\chrome.exe`,
		`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`,
		`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
		`C:\Program Files\Microsoft\Edge\Application\msedge.exe`,
		"/usr/bin/chromium",
		"/usr/bin/chromium-browser",
		"/usr/bin/google-chrome",
	}
	for _, c := range candidates {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c
		}
	}
	for _, name := range []string{"chrome", "chromium", "msedge", "google-chrome"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	return ""
}

// Generic Node 24+ CDP driver (uses built-in fetch + WebSocket, zero external npm packages).
const genericHeadlessCDPVerifierScript = `
const http = require('http');
const fs = require('fs');
const path = require('path');
const { spawn } = require('child_process');

const [,, browserBin, targetUrl, screenshotOut] = process.argv;

function sleep(ms) { return new Promise(r => setTimeout(r, ms)); }

async function run() {
  const userDataDir = fs.mkdtempSync(path.join(require('os').tmpdir(), 'lc-cdp-'));
  const port = 19222 + Math.floor(Math.random() * 15000);
  const chrome = spawn(browserBin, [
    '--headless=new',
    '--disable-gpu',
    '--no-sandbox',
    '--disable-dev-shm-usage',
    '--no-first-run',
    '--no-default-browser-check',
    '--disable-extensions',
    '--autoplay-policy=no-user-gesture-required',
    '--remote-debugging-port=' + port,
    '--user-data-dir=' + userDataDir,
    'about:blank'
  ], { stdio: 'ignore', windowsHide: true });

  const report = {
    ok: false,
    http_status: 0,
    console_errors: [],
    page_errors: [],
    network_errors: [],
    rendered_non_blank: false,
    distinct_colors: 0,
    interactive_changed: false,
    mobile_overflow_ok: true,
    screenshot_saved: false
  };

  try {
    let wsUrl = '';
    for (let i = 0; i < 120; i++) {
      try {
        const res = await fetch('http://127.0.0.1:' + port + '/json/list');
        const list = await res.json();
        const page = list.find(t => t.type === 'page' && t.webSocketDebuggerUrl);
        if (page) { wsUrl = page.webSocketDebuggerUrl; break; }
      } catch (_) {}
      await sleep(150);
    }
    if (!wsUrl) throw new Error('Headless browser CDP endpoint did not start in time.');

    const ws = new WebSocket(wsUrl);
    await new Promise((resolve, reject) => {
      ws.addEventListener('open', resolve, { once: true });
      ws.addEventListener('error', reject, { once: true });
    });

    let msgId = 0;
    const pending = new Map();
    ws.addEventListener('message', (ev) => {
      const msg = JSON.parse(String(ev.data));
      if (msg.id && pending.has(msg.id)) {
        const { resolve, reject } = pending.get(msg.id);
        pending.delete(msg.id);
        if (msg.error) reject(new Error(msg.error.message || 'CDP error'));
        else resolve(msg.result || {});
      } else if (msg.method === 'Runtime.exceptionThrown') {
        const det = msg.params && msg.params.exceptionDetails;
        const txt = (det && det.exception && det.exception.description) || (det && det.text) || 'Uncaught exception';
        report.page_errors.push(String(txt).slice(0, 400));
      } else if (msg.method === 'Runtime.consoleAPICalled') {
        if (msg.params && msg.params.type === 'error') {
          const args = (msg.params.args || []).map(a => a.value || a.description || '').join(' ');
          report.console_errors.push(args.slice(0, 400));
        }
      } else if (msg.method === 'Network.responseReceived') {
        const resp = msg.params && msg.params.response;
        if (resp) {
          if (msg.params.type === 'Document' || resp.url === targetUrl || report.http_status === 0) {
            if (resp.status >= 200 && resp.status < 400) report.http_status = resp.status;
          }
          const isFavicon = /\/favicon\.ico(\?|$)/i.test(String(resp.url || ''));
          if (resp.status >= 400 && !isFavicon) report.network_errors.push(resp.status + ' ' + resp.url);
        }
      }
    });

    function send(method, params = {}) {
      const id = ++msgId;
      return new Promise((resolve, reject) => {
        pending.set(id, { resolve, reject });
        ws.send(JSON.stringify({ id, method, params }));
      });
    }

    await send('Page.enable');
    await send('Runtime.enable');
    await send('Network.enable');
    await send('Emulation.setDeviceMetricsOverride', { width: 1024, height: 768, deviceScaleFactor: 1, mobile: false });
    await send('Page.navigate', { url: targetUrl });
    await sleep(900);

    // 1. Inspect initial DOM/Canvas rendering
    const inspectExpr = '(' + (function() {
      const body = document.body;
      const bodyRect = body ? body.getBoundingClientRect() : { width: 0, height: 0 };
      const textLen = body ? (body.innerText || '').trim().length : 0;
      const canvases = Array.from(document.querySelectorAll('canvas'));
      let distinctColors = 0;
      let canvasSig = '';
      if (canvases.length > 0) {
        const c = canvases[0];
        const w = c.width || 0, h = c.height || 0;
        if (w > 0 && h > 0) {
          try {
            const ctx = c.getContext('2d');
            if (ctx) {
              const data = ctx.getImageData(0, 0, w, h).data;
              const colors = new Set();
              const step = Math.max(4, Math.floor((w * h) / 2500)) * 4;
              let hash = 0;
              for (let i = 0; i < data.length; i += step) {
                const r = data[i] >> 4, g = data[i+1] >> 4, b = data[i+2] >> 4, a = data[i+3] >> 4;
                colors.add(r + ',' + g + ',' + b + ',' + a);
                hash = ((hash * 31) + data[i] + data[i+1] + data[i+2]) | 0;
              }
              distinctColors = colors.size;
              canvasSig = w + 'x' + h + ':' + distinctColors + ':' + hash;
            }
          } catch (_) {}
        }
      }
      const domSig = textLen + ':' + document.querySelectorAll('*').length + ':' + (body ? body.innerHTML.length : 0);
      return { width: bodyRect.width, height: bodyRect.height, textLen, canvasCount: canvases.length, distinctColors, canvasSig, domSig };
    }).toString() + ')()';

    const initEval = await send('Runtime.evaluate', { expression: inspectExpr, returnByValue: true });
    const before = initEval.result && initEval.result.value ? initEval.result.value : {};
    report.distinct_colors = before.distinctColors || 0;
    report.rendered_non_blank = (before.distinctColors >= 2) || (before.textLen > 5 && before.height > 20);

    // 2. Click any primary visible button (generic start/submit/action trigger) + dispatch generic keyboard/pointer input
    const interactDownExpr = '(' + (function() {
      const btns = Array.from(document.querySelectorAll('button, [role="button"], input[type="button"], input[type="submit"]'));
      const vis = btns.find(b => b.offsetWidth > 0 && b.offsetHeight > 0);
      if (vis) vis.click();
      const c = document.querySelector('canvas');
      if (c) { c.focus && c.focus(); c.dispatchEvent(new MouseEvent('click', { bubbles: true })); }
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', code: 'Enter', bubbles: true }));
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', code: 'ArrowRight', bubbles: true }));
      window.dispatchEvent(new KeyboardEvent('keydown', { key: ' ', code: 'Space', bubbles: true }));
    }).toString() + ')()';
    await send('Runtime.evaluate', { expression: interactDownExpr, returnByValue: true });
    await sleep(600);
    const interactUpExpr = '(' + (function() {
      window.dispatchEvent(new KeyboardEvent('keyup', { key: 'ArrowRight', code: 'ArrowRight', bubbles: true }));
      window.dispatchEvent(new KeyboardEvent('keyup', { key: ' ', code: 'Space', bubbles: true }));
    }).toString() + ')()';
    await send('Runtime.evaluate', { expression: interactUpExpr, returnByValue: true });
    await sleep(300);

    const afterEval = await send('Runtime.evaluate', { expression: inspectExpr, returnByValue: true });
    const after = afterEval.result && afterEval.result.value ? afterEval.result.value : {};
    if ((after.distinctColors || 0) > report.distinct_colors) {
      report.distinct_colors = after.distinctColors;
      report.rendered_non_blank = true;
    }
    report.interactive_changed = (after.canvasSig !== before.canvasSig) || (after.domSig !== before.domSig);

    // 3. Capture real PNG screenshot
    if (screenshotOut) {
      const shot = await send('Page.captureScreenshot', { format: 'png' });
      if (shot && shot.data) {
        fs.mkdirSync(path.dirname(screenshotOut), { recursive: true });
        fs.writeFileSync(screenshotOut, Buffer.from(shot.data, 'base64'));
        report.screenshot_saved = true;
      }
    }

    // 4. Mobile viewport overflow check (390x844)
    await send('Emulation.setDeviceMetricsOverride', { width: 390, height: 844, deviceScaleFactor: 2, mobile: true });
    await sleep(250);
    const mobEval = await send('Runtime.evaluate', {
      expression: '({ sw: document.documentElement.scrollWidth, cw: document.documentElement.clientWidth })',
      returnByValue: true
    });
    const mob = mobEval.result && mobEval.result.value ? mobEval.result.value : { sw: 390, cw: 390 };
    report.mobile_overflow_ok = (mob.sw <= mob.cw + 24);

    ws.close();
    report.ok = (report.page_errors.length === 0) && (report.console_errors.length === 0) && (report.network_errors.length === 0) && report.rendered_non_blank;
  } catch (err) {
    report.page_errors.push(String(err && err.message ? err.message : err));
    report.ok = false;
  } finally {
    try { chrome.kill(); } catch (_) {}
    try { fs.rmSync(userDataDir, { recursive: true, force: true }); } catch (_) {}
  }
  process.stdout.write(JSON.stringify(report));
}

run();
`

// RunGenericProjectRuntimeVerification runs static quality gates, real tests, and (for web apps) real headless-Chrome verification.
func RunGenericProjectRuntimeVerification(ctx context.Context, project, entry string) RuntimeVerificationReport {
	report := RuntimeVerificationReport{
		ProjectType:      "generic",
		MobileOverflowOK: true,
	}

	// 1. Static code quality & stub/contract audit across workspace
	defects := validateWorkspaceBeforeFinish(project)
	for _, d := range defects {
		if d.Severity == "BLOCKER" {
			report.CodeDefects = append(report.CodeDefects, fmt.Sprintf("[%s] %s: %s", d.Code, d.Path, d.Message))
		}
	}

	// 2. Discover & run automated tests if present
	runProjectTestsForVerification(ctx, project, &report)

	// 3. Check if workspace has a web entrypoint (index.html)
	webEntry := strings.TrimSpace(entry)
	if webEntry == "" {
		for _, cand := range []string{"index.html", filepath.Join("public", "index.html"), filepath.Join("dist", "index.html")} {
			if info, err := os.Stat(filepath.Join(project, cand)); err == nil && !info.IsDir() {
				webEntry = filepath.ToSlash(cand)
				break
			}
		}
	}

	if webEntry != "" {
		report.ProjectType = "web"
		report.Entry = webEntry
		verifyWebAppHeadless(ctx, project, webEntry, &report)
	} else {
		// Non-web project: pass if no static blockers and tests passed (or no tests failed)
		report.RenderedNonBlank = true
		report.InteractiveChanged = true
		report.OK = len(report.CodeDefects) == 0 && (!report.TestsRan || report.TestsPassed)
	}

	// Final aggregate gate: blockers or failed tests ALWAYS fail overall verification
	if len(report.CodeDefects) > 0 {
		report.OK = false
	}
	if report.TestsRan && !report.TestsPassed {
		report.OK = false
	}
	if report.OK {
		report.Summary = fmt.Sprintf("VERIFIED OK (%s): 0 runtime/console/stub errors", report.ProjectType)
		if report.TestsRan {
			report.Summary += ", tests passed"
		}
		if report.ProjectType == "web" {
			report.Summary += fmt.Sprintf(", rendered (%d colors), interactive=%v", report.DistinctColors, report.InteractiveChanged)
		}
	} else {
		reasons := []string{}
		if len(report.CodeDefects) > 0 {
			reasons = append(reasons, fmt.Sprintf("%d code/stub defect(s)", len(report.CodeDefects)))
		}
		if len(report.PageErrors) > 0 {
			reasons = append(reasons, fmt.Sprintf("%d page error(s)", len(report.PageErrors)))
		}
		if len(report.ConsoleErrors) > 0 {
			reasons = append(reasons, fmt.Sprintf("%d console error(s)", len(report.ConsoleErrors)))
		}
		if len(report.NetworkErrors) > 0 {
			reasons = append(reasons, fmt.Sprintf("%d HTTP error(s)", len(report.NetworkErrors)))
		}
		if report.ProjectType == "web" && !report.RenderedNonBlank {
			reasons = append(reasons, "blank/empty render")
		}
		if report.TestsRan && !report.TestsPassed {
			reasons = append(reasons, "tests failed")
		}
		report.Summary = "VERIFICATION FAILED: " + strings.Join(reasons, "; ")
	}
	return report
}

func runProjectTestsForVerification(ctx context.Context, project string, report *RuntimeVerificationReport) {
	tctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()

	// Check Node tests (*test*.js / *.test.mjs)
	hasNodeTest := false
	if entries, err := os.ReadDir(project); err == nil {
		for _, e := range entries {
			low := strings.ToLower(e.Name())
			if !e.IsDir() && (strings.HasSuffix(low, ".js") || strings.HasSuffix(low, ".mjs")) && (strings.Contains(low, "test") || strings.Contains(low, "spec")) {
				hasNodeTest = true
				break
			}
		}
	}
	if hasNodeTest && commandExistsOnPath("node") {
		cmd := exec.CommandContext(tctx, "node", "--test")
		cmd.Dir = project
		hideCommandWindow(cmd)
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		err := cmd.Run()
		report.TestsRan = true
		report.TestsPassed = err == nil
		report.TestOutput = truncateText(strings.TrimSpace(out.String()), 2500)
		return
	}

	if _, err := os.Stat(filepath.Join(project, "go.mod")); err == nil && commandExistsOnPath("go") {
		report.ProjectType = "go"
		cmd := exec.CommandContext(tctx, "go", "test", "./...")
		cmd.Dir = project
		hideCommandWindow(cmd)
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		err := cmd.Run()
		report.TestsRan = true
		report.TestsPassed = err == nil
		report.TestOutput = truncateText(strings.TrimSpace(out.String()), 2500)
		return
	}

	if _, err := os.Stat(filepath.Join(project, "pyproject.toml")); err == nil && commandExistsOnPath("pytest") {
		report.ProjectType = "python"
		cmd := exec.CommandContext(tctx, "pytest", "-q")
		cmd.Dir = project
		hideCommandWindow(cmd)
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		err := cmd.Run()
		report.TestsRan = true
		report.TestsPassed = err == nil
		report.TestOutput = truncateText(strings.TrimSpace(out.String()), 2500)
	}
}

func verifyWebAppHeadless(ctx context.Context, project, webEntry string, report *RuntimeVerificationReport) {
	browserBin := findHeadlessBrowserBinary()
	if browserBin == "" || !commandExistsOnPath("node") {
		report.PageErrors = append(report.PageErrors, "Headless browser or Node runtime not found for live web verification.")
		report.OK = false
		return
	}

	// Start ephemeral local HTTP static server for the project directory
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		report.PageErrors = append(report.PageErrors, "Failed to bind ephemeral verification server: "+err.Error())
		return
	}
	srv := &http.Server{Handler: http.FileServer(http.Dir(project))}
	go func() { _ = srv.Serve(ln) }()
	defer func() {
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer shutCancel()
		_ = srv.Shutdown(shutCtx)
	}()

	targetURL := fmt.Sprintf("http://%s/%s", ln.Addr().String(), strings.TrimPrefix(webEntry, "/"))
	screenshotFile := filepath.Join(project, ".localcode", "last_preview.png")

	scriptFile, err := os.CreateTemp("", "lc-cdp-verify-*.cjs")
	if err != nil {
		report.PageErrors = append(report.PageErrors, err.Error())
		return
	}
	scriptPath := scriptFile.Name()
	_, _ = scriptFile.WriteString(genericHeadlessCDPVerifierScript)
	_ = scriptFile.Close()
	defer os.Remove(scriptPath)

	vctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(vctx, "node", scriptPath, browserBin, targetURL, screenshotFile)
	hideCommandWindow(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	_ = cmd.Run()

	var parsed struct {
		OK                 bool     `json:"ok"`
		HTTPStatus         int      `json:"http_status"`
		ConsoleErrors      []string `json:"console_errors"`
		PageErrors         []string `json:"page_errors"`
		NetworkErrors      []string `json:"network_errors"`
		RenderedNonBlank   bool     `json:"rendered_non_blank"`
		DistinctColors     int      `json:"distinct_colors"`
		InteractiveChanged bool     `json:"interactive_changed"`
		MobileOverflowOK   bool     `json:"mobile_overflow_ok"`
		ScreenshotSaved    bool     `json:"screenshot_saved"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &parsed); err != nil {
		report.PageErrors = append(report.PageErrors, "Headless verifier failed: "+truncateText(strings.TrimSpace(stderr.String()+" "+stdout.String()), 500))
		report.OK = false
		return
	}

	report.HTTPStatus = parsed.HTTPStatus
	report.ConsoleErrors = parsed.ConsoleErrors
	report.PageErrors = parsed.PageErrors
	report.NetworkErrors = parsed.NetworkErrors
	report.RenderedNonBlank = parsed.RenderedNonBlank
	report.DistinctColors = parsed.DistinctColors
	report.InteractiveChanged = parsed.InteractiveChanged
	report.MobileOverflowOK = parsed.MobileOverflowOK
	report.OK = parsed.OK && parsed.MobileOverflowOK

	if parsed.ScreenshotSaved {
		report.ScreenshotPath = filepath.ToSlash(filepath.Join(".localcode", "last_preview.png"))
		if pngBytes, err := os.ReadFile(screenshotFile); err == nil && len(pngBytes) > 0 && len(pngBytes) < 2<<20 {
			report.ScreenshotDataURL = "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)
		}
	}
}
