//go:build windows

// Claude Usage Bar - shows your claude.ai plan usage (5-hour and weekly limits)
// as a small pill on the Claude desktop app's title bar, plus a tray icon.
package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	msgTray       = WM_APP + 1
	msgUpdated    = WM_APP + 2
	msgAccountRes = WM_APP + 3

	timerTrack   = 1
	timerRefresh = 2

	idRefresh     = 100
	idOverlay     = 101
	idStartup     = 102
	idOpenUsage   = 103
	idAddAccount  = 104
	idRemove      = 105
	idResetPos    = 106
	idExit        = 107
	idWebApps     = 108
	idWebSignIn   = 109
	idAccountBase = 200
	idOrgBase     = 300

	keyColor = 0x00FF00FF // magenta (transparent)
)

type theme struct{ bg, text, dim, track uint32 }

type seg struct {
	text  string
	color uint32
	bar   bool
	frac  float64
	fill  uint32
	gapL  int32
}

type accountResult struct {
	key string
	org *org
	err error
}

type App struct {
	cfg   *Config
	hInst uintptr

	mainHwnd, overlay, dlg, dlgEdit uintptr
	claude                          uintptr
	claudePid                       uint32
	claudeKind                      uint8 // kindDesktop or kindWebApp for a.claude
	locHook, fgHook                 uintptr
	pidCache                        map[uint32]uint8
	taskbarMsg                      uint32
	trayIcon                        uintptr
	tick                            int

	mu        sync.Mutex
	usage     *Usage
	lastErr   error
	fetching  bool
	lastFetch time.Time
	gen       int
	pending   *accountResult

	// webview (embedded sign-in) state — touched only on the UI thread
	wv            *WebView
	webHost       uintptr
	webProfile    string
	webNeedSignIn bool
	webStarting   bool
	webFailShown  bool

	// overlay state
	visible    bool
	lastRect   RECT
	scale      float64
	font       uintptr
	fontScale  float64
	th         theme
	hover      bool
	tracking   bool
	dragging   bool
	moved      bool
	dragStart  POINT
	dragOffR   float64
	dragOffT   float64
	dialogFont uintptr
}

var app = &App{pidCache: map[uint32]uint8{}, scale: 1}

func main() {
	runtime.LockOSThread()
	// Windowed apps have no console, so Go's crash report would be lost.
	// Send it to a file next to the diagnostic log.
	if dir, err := os.UserConfigDir(); err == nil {
		os.MkdirAll(filepath.Join(dir, "ClaudeUsageBar"), 0o700)
		if f, err := os.OpenFile(filepath.Join(dir, "ClaudeUsageBar", "crash.log"),
			os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
			debug.SetCrashOutput(f, debug.CrashOptions{})
		}
	}

	name := u16("Local\\ClaudeUsageBar.SingleInstance")
	h, _, err := pCreateMutexW.Call(0, 0, up(name))
	if h != 0 && err == syscall.Errno(ERROR_ALREADY_EXISTS) {
		return
	}

	if pSetProcessDpiAwarenessContext.Find() == nil {
		pSetProcessDpiAwarenessContext.Call(^uintptr(3)) // PER_MONITOR_AWARE_V2
	} else {
		pSetProcessDPIAware.Call()
	}

	winEventCb = syscall.NewCallback(winEventProc)
	app.cfg = loadConfig()
	debugLog = app.cfg.DebugLog
	if app.cfg.UserAgent != "" {
		browserUA = app.cfg.UserAgent
	}
	app.hInst, _, _ = pGetModuleHandleW.Call(0)
	app.th = themeFor(rgb(32, 32, 30))
	app.run()
}

func (a *App) run() {
	cursor, _, _ := pLoadCursorW.Call(0, 32512)
	register := func(name string, proc uintptr, bg uintptr) {
		wc := WNDCLASSEXW{LpfnWndProc: proc, HInstance: a.hInst, HCursor: cursor,
			HbrBackground: bg, LpszClassName: u16(name)}
		wc.CbSize = uint32(unsafe.Sizeof(wc))
		pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	}
	register("ClaudeUsageBarMain", syscall.NewCallback(mainProc), 0)
	register("ClaudeUsageBarPill", syscall.NewCallback(overlayProc), 0)
	register("ClaudeUsageBarDialog", syscall.NewCallback(dialogProc), 16 /*COLOR_BTNFACE+1*/)
	register("ClaudeUsageBarWeb", syscall.NewCallback(webHostProc), 16 /*COLOR_BTNFACE+1*/)

	a.mainHwnd, _, _ = pCreateWindowExW.Call(WS_EX_TOOLWINDOW, up(u16("ClaudeUsageBarMain")), up(u16("Claude Usage Bar")),
		WS_POPUP, 0, 0, 0, 0, 0, 0, a.hInst, 0)
	a.overlay, _, _ = pCreateWindowExW.Call(WS_EX_LAYERED|WS_EX_TOOLWINDOW|WS_EX_NOACTIVATE,
		up(u16("ClaudeUsageBarPill")), up(u16("Claude Usage")), WS_POPUP, 0, 0, 10, 10, 0, 0, a.hInst, 0)
	pSetLayeredWindowAttributes.Call(a.overlay, keyColor, 0, LWA_COLORKEY)

	r, _, _ := pRegisterWindowMessageW.Call(up(u16("TaskbarCreated")))
	a.taskbarMsg = uint32(r)
	a.updateTray(NIM_ADD)

	a.fgHook, _, _ = pSetWinEventHook.Call(EVENT_SYSTEM_FOREGROUND, EVENT_SYSTEM_MINIMIZEEND, 0,
		winEventCb, 0, 0, WINEVENT_SKIPOWNPROCESS)

	pSetTimer.Call(a.mainHwnd, timerTrack, 1000, 0)
	pSetTimer.Call(a.mainHwnd, timerRefresh, uintptr(a.cfg.RefreshSeconds*1000), 0)

	a.findClaude()
	a.reposition()
	if len(a.cfg.Accounts) == 0 {
		// Default to embedded sign-in: a real browser engine handles login and
		// Cloudflare, so nothing has to be pasted.
		a.cfg.Accounts = append(a.cfg.Accounts, &Account{Name: "My Claude", Web: true, Profile: "default"})
		a.cfg.Active = 0
		a.cfg.save()
	}
	a.refresh()

	var m MSG
	for {
		r, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		if a.dlg != 0 {
			if r, _, _ := pIsDialogMessageW.Call(a.dlg, uintptr(unsafe.Pointer(&m))); r != 0 {
				continue
			}
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		pDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	a.updateTray(NIM_DELETE)
	if a.fgHook != 0 {
		pUnhookWinEvent.Call(a.fgHook)
	}
	if a.locHook != 0 {
		pUnhookWinEvent.Call(a.locHook)
	}
}

// ---------------- fetching ----------------

func (a *App) refresh() {
	acc := a.cfg.active()
	if acc != nil && acc.Web {
		a.webRefresh(acc)
		return
	}
	a.mu.Lock()
	if a.fetching || acc == nil {
		a.mu.Unlock()
		return
	}
	if acc.key == "" {
		a.lastErr = errAuth
		a.mu.Unlock()
		a.afterUpdate()
		return
	}
	a.fetching = true
	gen := a.gen
	key, orgID := acc.key, acc.OrgID
	a.mu.Unlock()

	cfgUA := a.cfg.UserAgent
	go func() {
		var u *Usage
		var err error
		c := cred{cookie: cookieHeader(key)}

		var winUA string
		if err == nil {
			// Try user-agents in turn; cf_clearance only passes with the UA that
			// earned it, so on a Cloudflare block we fall back to other candidates.
			for _, ua := range uaCandidates(cfgUA) {
				c.ua = ua
				u, _, err = fetchAll(c, &orgID)
				if err != errBlocked {
					if err == nil {
						winUA = ua
					}
					break
				}
			}
		}

		a.mu.Lock()
		a.fetching = false
		if gen == a.gen {
			a.lastFetch = time.Now()
			a.lastErr = err
			if err == nil {
				a.usage = u
				acc.key = key
				if acc.OrgID == "" {
					acc.OrgID = orgID
				}
				// Cache the UA that worked so later refreshes skip the retries.
				if winUA != "" && winUA != a.cfg.UserAgent {
					a.cfg.UserAgent = winUA
					browserUA = winUA
					a.cfg.save()
				}
			}
		}
		a.mu.Unlock()
		pPostMessageW.Call(a.mainHwnd, msgUpdated, 0, 0)
	}()
}

// fetchAll resolves the org (if needed) and fetches usage with one credential.
// It returns the org display name so an auto account can relabel itself.
func fetchAll(c cred, orgID *string) (*Usage, string, error) {
	var name string
	if *orgID == "" {
		o, err := fetchPrimaryOrg(c)
		if err != nil {
			return nil, "", err
		}
		*orgID = o.UUID
		name = orgDisplayName(o.Name)
	}
	u, err := fetchUsage(c, *orgID)
	return u, name, err
}

// uaCandidates lists user-agents to try, best first: the configured/cached one,
// then a plain Chrome UA.
func uaCandidates(configured string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	add(configured)
	add(defaultUA)
	return out
}

// ---------------- WebView2 embedded sign-in ----------------

type orgInfo struct {
	UUID string   `json:"uuid"`
	Name string   `json:"name"`
	Caps []string `json:"caps"`
}

// webOrgs is the org list from the last successful web fetch (UI thread only).
var webOrgs []orgInfo

// ensureWeb creates the host window and starts the WebView2 engine once.
func (a *App) ensureWeb() bool {
	if a.wv != nil {
		return true
	}
	if a.webHost == 0 {
		s := float64(dpiForWindow(0)) / 96
		W, H := int32(560*s), int32(720*s)
		sw, _, _ := pGetSystemMetrics.Call(SM_CXSCREEN)
		sh, _, _ := pGetSystemMetrics.Call(SM_CYSCREEN)
		x, y := (int32(sw)-W)/2, (int32(sh)-H)/2
		a.webHost, _, _ = pCreateWindowExW.Call(0, up(u16("ClaudeUsageBarWeb")),
			up(u16("Sign in to Claude - Claude Usage Bar")),
			WS_CAPTION|WS_SYSMENU|0x00040000 /*WS_THICKFRAME*/ |0x00020000, /*WS_MINIMIZEBOX*/
			uintptr(x), uintptr(y), uintptr(W), uintptr(H), 0, 0, a.hInst, 0)
	}
	a.wv = &WebView{host: a.webHost}
	a.webStarting = true
	if err := a.wv.start("default"); err != nil {
		a.webStarting = false
		a.wv = nil
		a.webFailed(0)
		return false
	}
	return true
}

func (a *App) webRefresh(acc *Account) {
	if !a.ensureWeb() {
		return
	}
	if a.wv == nil || !a.wv.ready || !a.wv.navDone {
		return // a fetch fires automatically once navigation completes
	}
	a.wv.exec(fetchScript(acc.OrgID))
}

// webFailed: the WebView2 runtime is missing or failed to start. Fall back.
// Shows the prompt only once per session to avoid repeated pop-ups.
func (a *App) webFailed(hr int32) {
	a.mu.Lock()
	a.lastErr = errNoWebView2
	already := a.webFailShown
	a.webFailShown = true
	a.mu.Unlock()
	a.afterUpdate()
	if already {
		return
	}
	msg := "The embedded sign-in couldn't start the Microsoft Edge WebView2 engine " +
		"on this machine (the runtime is installed, but initializing it failed).\n\n" +
		"To troubleshoot, set \"debugLog\": true in %APPDATA%\\ClaudeUsageBar\\config.json " +
		"and run again; details go to webview.log in the same folder.\n\n" +
		"Use manual sign-in instead for now?"
	if messageBox(a.webHost, msg, "Claude Usage Bar", MB_YESNO|MB_ICONQUESTION) == IDYES {
		a.showAddDialog()
	}
}

func (a *App) onWebNavDone() {
	defer func() {
		if r := recover(); r != nil {
			wvLog("PANIC in onWebNavDone: %v", r)
		}
	}()
	// After each navigation, try a fetch. If signed in, it returns usage; if not,
	// it reports an error and we reveal the window for the user to sign in.
	acc := a.cfg.active()
	if acc != nil && acc.Web {
		a.wv.exec(fetchScript(acc.OrgID))
	}
}

// onWebMessage handles the JSON our page script posts back.
func (a *App) onWebMessage(s string) {
	defer func() {
		if r := recover(); r != nil {
			wvLog("PANIC in onWebMessage: %v", r)
		}
	}()
	wvLog("onWebMessage len=%d head=%.80q", len(s), s)
	a.webStarting = false
	var m struct {
		OK      bool                       `json:"ok"`
		OrgID   string                     `json:"orgId"`
		OrgName string                     `json:"orgName"`
		Orgs    []orgInfo                  `json:"orgs"`
		Usage   map[string]json.RawMessage `json:"usage"`
		Error   string                     `json:"error"`
	}
	if json.Unmarshal([]byte(s), &m) != nil || !m.OK {
		// Not signed in (or a transient error): show the sign-in window.
		a.showWebSignIn(true)
		a.mu.Lock()
		if a.usage == nil {
			a.lastErr = errAuth
		}
		a.mu.Unlock()
		a.afterUpdate()
		return
	}
	u, err := parseUsage(m.Usage)
	if err != nil {
		a.showWebSignIn(true)
		return
	}
	if len(m.Orgs) > 0 {
		// Each team usually appears twice: its Claude (chat) org and its API /
		// Console org with the same name. Only chat orgs have claude.ai usage.
		var chat []orgInfo
		for _, o := range m.Orgs {
			for _, c := range o.Caps {
				if c == "chat" {
					chat = append(chat, o)
					break
				}
			}
		}
		if len(chat) > 0 {
			webOrgs = chat
		} else {
			webOrgs = m.Orgs
		}
	}
	acc := a.cfg.active()
	if acc != nil && acc.Web {
		if acc.OrgID == "" {
			acc.OrgID = m.OrgID
		}
		if m.OrgName != "" {
			acc.Name = orgDisplayName(m.OrgName)
		}
		a.cfg.save()
	}
	a.mu.Lock()
	a.usage, a.lastErr, a.lastFetch = u, nil, time.Now()
	a.mu.Unlock()
	a.showWebSignIn(false) // signed in and working — hide the window
	a.afterUpdate()
}

// showWebSignIn reveals or hides the host window and the webview inside it.
func (a *App) showWebSignIn(show bool) {
	if a.webHost == 0 || a.wv == nil {
		return
	}
	a.webNeedSignIn = show
	if show {
		pShowWindow.Call(a.webHost, 5 /*SW_SHOW*/)
		pSetForegroundWindow.Call(a.webHost)
		var rc RECT
		pGetClientRect.Call(a.webHost, uintptr(unsafe.Pointer(&rc)))
		a.wv.setBounds(rc)
		a.wv.setVisible(true)
	} else {
		a.wv.setVisible(false)
		pShowWindow.Call(a.webHost, SW_HIDE)
	}
}

func webHostProc(hwnd, msg, wp, lp uintptr) uintptr {
	a := app
	switch msg {
	case 0x0005: // WM_SIZE
		if a.wv != nil {
			var rc RECT
			pGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
			a.wv.setBounds(rc)
		}
		return 0
	case WM_CLOSE:
		// Keep the session alive; just hide. Usage keeps refreshing in background.
		a.showWebSignIn(false)
		return 0
	}
	r, _, _ := pDefWindowProcW.Call(hwnd, msg, wp, lp)
	return r
}

// cookieHeader turns a stored manual credential into a Cookie header. The user
// may paste a bare sessionKey or a full "name=value; ..." cookie string.
func cookieHeader(stored string) string {
	if strings.Contains(stored, "=") {
		return stored
	}
	return "sessionKey=" + stored
}

// normalizeManualInput accepts either a bare sessionKey or a full cookie header
// (sessionKey=...; cf_clearance=...). A full header is kept so cf_clearance is
// sent; a bare value is cleaned of quotes and any "sessionKey=" prefix.
func normalizeManualInput(raw string) string {
	raw = strings.TrimSpace(strings.Trim(strings.TrimSpace(raw), "\"'"))
	if strings.Contains(raw, ";") || strings.Contains(strings.ToLower(raw), "cf_clearance") {
		// Full cookie header: tidy whitespace, drop any surrounding quotes.
		var parts []string
		for _, p := range strings.Split(raw, ";") {
			if p = strings.TrimSpace(p); p != "" {
				parts = append(parts, p)
			}
		}
		if sessionFromHeader(strings.Join(parts, "; ")) == "" {
			return cleanSessionKey(raw) // no sessionKey found; fall back
		}
		return strings.Join(parts, "; ")
	}
	return cleanSessionKey(raw)
}

func sessionFromHeader(h string) string {
	for _, part := range strings.Split(h, ";") {
		part = strings.TrimSpace(part)
		if strings.HasPrefix(part, "sessionKey=") {
			return strings.TrimPrefix(part, "sessionKey=")
		}
	}
	return ""
}

func orgDisplayName(name string) string {
	for _, suf := range []string{"'s Organization", "’s Organization"} {
		name = strings.TrimSuffix(name, suf)
	}
	return name
}

func (a *App) switchAccount(i int) {
	a.mu.Lock()
	a.gen++
	a.usage, a.lastErr, a.fetching = nil, nil, false
	a.mu.Unlock()
	a.cfg.Active = i
	a.cfg.save()
	a.afterUpdate()
	a.refresh()
}

func (a *App) afterUpdate() {
	a.updateTray(NIM_MODIFY)
	a.redrawPill()
}

func (a *App) redrawPill() {
	a.lastRect = RECT{} // force resize
	a.reposition()
	pInvalidateRect.Call(a.overlay, 0, 0)
}

// ---------------- Claude window tracking ----------------

// What a process (or window) is, for pill-attachment purposes.
const (
	kindNone    uint8 = iota
	kindDesktop       // the Claude desktop app (cfg.TargetProcess)
	kindBrowser       // a browser that may host claude.ai as an installed web app
	kindWebApp        // (windows only) a claude.ai web-app window in such a browser
)

func (a *App) pidKind(pid uint32) uint8 {
	if v, ok := a.pidCache[pid]; ok {
		return v
	}
	if len(a.pidCache) > 512 {
		a.pidCache = map[uint32]uint8{}
	}
	res := kindNone
	h, _, _ := pOpenProcess.Call(PROCESS_QUERY_LIMITED_INFORMATION, 0, uintptr(pid))
	if h != 0 {
		buf := make([]uint16, 1024)
		n := uint32(len(buf))
		if r, _, _ := pQueryFullProcessImageNameW.Call(h, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n))); r != 0 {
			exe := filepath.Base(syscall.UTF16ToString(buf[:n]))
			if strings.EqualFold(exe, a.cfg.TargetProcess) {
				res = kindDesktop
			} else {
				for _, b := range a.cfg.WebAppBrowsers {
					if strings.EqualFold(exe, b) {
						res = kindBrowser
						break
					}
				}
			}
		}
		pCloseHandle.Call(h)
	}
	a.pidCache[pid] = res
	return res
}

func windowPid(hwnd uintptr) uint32 {
	var pid uint32
	pGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	return pid
}

func (a *App) isClaudeMain(hwnd uintptr) bool { return a.windowKind(hwnd) != kindNone }

// windowKind reports whether hwnd is a main Claude window the pill can attach
// to: kindDesktop for the desktop app, kindWebApp for claude.ai running as an
// installed Edge/Chrome web app, kindNone otherwise.
func (a *App) windowKind(hwnd uintptr) uint8 {
	if v, _, _ := pIsWindowVisible.Call(hwnd); v == 0 {
		return kindNone
	}
	if o, _, _ := pGetWindow.Call(hwnd, GW_OWNER); o != 0 {
		return kindNone
	}
	if className(hwnd) != "Chrome_WidgetWin_1" {
		return kindNone
	}
	kind := a.pidKind(windowPid(hwnd))
	switch kind {
	case kindDesktop:
	case kindBrowser:
		if !a.cfg.WebApps || !a.isClaudeWebApp(hwnd) {
			return kindNone
		}
		kind = kindWebApp
	default:
		return kindNone
	}
	r := frameBounds(hwnd)
	if r.Right-r.Left > 300 && r.Bottom-r.Top > 200 {
		return kind
	}
	return kindNone
}

// isClaudeWebApp: a browser window that is an installed web app (not a tabbed
// window) currently showing claude.ai. Its title is the page title ("Claude" or
// "<chat name> - Claude"), which some browser versions prefix with the app name,
// so match "Claude" anywhere; the web-app ID check keeps normal tabs out.
var lastCandidateLog string

func (a *App) isClaudeWebApp(hwnd uintptr) bool {
	title := windowText(hwnd)
	if !strings.Contains(title, "Claude") {
		return false
	}
	id := windowAppID(hwnd)
	ok := isWebAppID(id)
	if debugLog { // log each distinct candidate once, not on every timer tick
		if line := fmt.Sprintf("%q appID=%q match=%v", title, id, ok); line != lastCandidateLog {
			lastCandidateLog = line
			wvLog("web-app candidate %s", line)
		}
	}
	return ok
}

var enumBest uintptr
var enumArea int64

func enumProc(hwnd, _ uintptr) uintptr {
	if app.isClaudeMain(hwnd) {
		r := frameBounds(hwnd)
		area := int64(r.Right-r.Left) * int64(r.Bottom-r.Top)
		if area > enumArea {
			enumBest, enumArea = hwnd, area
		}
	}
	return 1
}

var enumCb = syscall.NewCallback(enumProc)

func (a *App) findClaude() {
	enumBest, enumArea = 0, 0
	pEnumWindows.Call(enumCb, 0)
	a.setClaude(enumBest)
}

// offsets returns the saved pill position for the kind of window it's on; the
// desktop app and browser web-app windows have different title-bar layouts.
func (a *App) offsets() (right, top *float64) {
	if a.claudeKind == kindWebApp {
		return &a.cfg.WebOffsetRight, &a.cfg.WebOffsetTop
	}
	return &a.cfg.OffsetRight, &a.cfg.OffsetTop
}

func (a *App) setClaude(hwnd uintptr) {
	if hwnd == a.claude {
		return
	}
	a.claude = hwnd
	pid := uint32(0)
	a.claudeKind = kindNone
	if hwnd != 0 {
		pid = windowPid(hwnd)
		a.claudeKind = a.windowKind(hwnd)
		if a.claudeKind == kindNone {
			a.claudeKind = kindDesktop
		}
	}
	a.lastRect = RECT{} // offsets differ between desktop and web-app windows
	if pid != a.claudePid {
		if a.locHook != 0 {
			pUnhookWinEvent.Call(a.locHook)
			a.locHook = 0
		}
		a.claudePid = pid
		if pid != 0 {
			a.locHook, _, _ = pSetWinEventHook.Call(EVENT_OBJECT_DESTROY, EVENT_OBJECT_LOCATIONCHANGE, 0,
				winEventCb, uintptr(pid), 0, WINEVENT_SKIPOWNPROCESS)
		}
	}
}

var winEventCb uintptr

func winEventProc(hook, event, hwnd, idObject, idChild, thread, evTime uintptr) uintptr {
	a := app
	switch event {
	case EVENT_SYSTEM_FOREGROUND:
		if hwnd != a.claude && a.isClaudeMain(hwnd) {
			a.setClaude(hwnd)
		}
		a.reposition()
		if hwnd == a.claude && time.Since(a.lastFetch) > 60*time.Second {
			a.refresh()
		}
	case EVENT_SYSTEM_MINIMIZESTART, EVENT_SYSTEM_MINIMIZEEND:
		if hwnd == a.claude {
			a.reposition()
		}
	case EVENT_OBJECT_LOCATIONCHANGE, EVENT_OBJECT_SHOW, EVENT_OBJECT_HIDE, EVENT_OBJECT_DESTROY:
		if hwnd == a.claude && int32(idObject) == 0 {
			if event == EVENT_OBJECT_DESTROY {
				a.setClaude(0)
				a.findClaude()
			}
			a.reposition()
		}
	}
	return 0
}

func frameBounds(hwnd uintptr) RECT {
	var r RECT
	if pDwmGetWindowAttribute.Find() == nil {
		if hr, _, _ := pDwmGetWindowAttribute.Call(hwnd, DWMWA_EXTENDED_FRAME_BOUNDS,
			uintptr(unsafe.Pointer(&r)), unsafe.Sizeof(r)); hr == 0 {
			return r
		}
	}
	pGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	return r
}

func isCloaked(hwnd uintptr) bool {
	var c uint32
	if pDwmGetWindowAttribute.Find() != nil {
		return false
	}
	hr, _, _ := pDwmGetWindowAttribute.Call(hwnd, DWMWA_CLOAKED, uintptr(unsafe.Pointer(&c)), 4)
	return hr == 0 && c != 0
}

func (a *App) hideOverlay() {
	if a.visible {
		pShowWindow.Call(a.overlay, SW_HIDE)
		a.visible = false
	}
}

func (a *App) reposition() {
	c := a.claude
	if !a.cfg.ShowOverlay || c == 0 {
		a.hideOverlay()
		return
	}
	if ok, _, _ := pIsWindow.Call(c); ok == 0 {
		a.setClaude(0)
		a.hideOverlay()
		return
	}
	vis, _, _ := pIsWindowVisible.Call(c)
	ico, _, _ := pIsIconic.Call(c)
	if vis == 0 || ico != 0 || isCloaked(c) {
		a.hideOverlay()
		return
	}
	b := frameBounds(c)
	a.scale = float64(dpiForWindow(c)) / 96
	w, h := a.measure()
	offR, offT := a.offsets()
	x := b.Right - int32(math.Round(*offR*a.scale)) - w
	y := b.Top + int32(math.Round(*offT*a.scale))
	if x < b.Left+4 {
		x = b.Left + 4
	}
	if x+w > b.Right-4 {
		x = b.Right - 4 - w
	}
	if y < b.Top {
		y = b.Top
	}
	if y+h > b.Bottom {
		y = b.Bottom - h
	}
	nr := RECT{x, y, x + w, y + h}

	prev, _, _ := pGetWindow.Call(c, GW_HWNDPREV)
	flags := uintptr(SWP_NOACTIVATE | SWP_SHOWWINDOW | SWP_NOOWNERORDER)
	if prev == a.overlay {
		if nr == a.lastRect && a.visible {
			return
		}
		flags |= SWP_NOZORDER
	}
	sizeChanged := nr.Right-nr.Left != a.lastRect.Right-a.lastRect.Left || nr.Bottom-nr.Top != a.lastRect.Bottom-a.lastRect.Top
	pSetWindowPos.Call(a.overlay, prev, uintptr(x), uintptr(y), uintptr(w), uintptr(h), flags)
	a.lastRect = nr
	a.visible = true
	if sizeChanged {
		pInvalidateRect.Call(a.overlay, 0, 0)
	}
}

// ---------------- theme ----------------

func lum(c uint32) float64 {
	r, g, b := float64(c&0xFF), float64(c>>8&0xFF), float64(c>>16&0xFF)
	return (0.299*r + 0.587*g + 0.114*b) / 255
}

func blend(a, b uint32, t float64) uint32 {
	mix := func(x, y uint32) uint8 { return uint8(math.Round(float64(x)*(1-t) + float64(y)*t)) }
	return rgb(mix(a&0xFF, b&0xFF), mix(a>>8&0xFF, b>>8&0xFF), mix(a>>16&0xFF, b>>16&0xFF))
}

func themeFor(sample uint32) theme {
	if lum(sample) < 0.5 {
		bg := blend(sample, rgb(255, 255, 255), 0.09)
		return theme{bg: bg, text: rgb(236, 234, 227), dim: rgb(160, 157, 148), track: blend(bg, rgb(255, 255, 255), 0.18)}
	}
	bg := blend(sample, rgb(0, 0, 0), 0.07)
	return theme{bg: bg, text: rgb(40, 39, 36), dim: rgb(112, 109, 100), track: blend(bg, rgb(0, 0, 0), 0.15)}
}

func (a *App) updateTheme() {
	var nt theme
	switch a.cfg.Theme {
	case "dark":
		nt = themeFor(rgb(32, 32, 30))
	case "light":
		nt = themeFor(rgb(245, 244, 239))
	default:
		if !a.visible {
			return
		}
		r := a.lastRect
		x, y := r.Left-int32(8*a.scale), (r.Top+r.Bottom)/2
		b := frameBounds(a.claude)
		if x <= b.Left {
			x = r.Right + int32(8*a.scale)
		}
		dc, _, _ := pGetDC.Call(0)
		px, _, _ := pGetPixel.Call(dc, uintptr(x), uintptr(y))
		pReleaseDC.Call(0, dc)
		if uint32(px) == 0xFFFFFFFF {
			return
		}
		nt = themeFor(uint32(px) & 0xFFFFFF)
	}
	if nt != a.th {
		a.th = nt
		pInvalidateRect.Call(a.overlay, 0, 0)
	}
}

// ---------------- overlay content ----------------

func usageColor(p float64) uint32 {
	switch {
	case p >= 80:
		return rgb(222, 94, 72)
	case p >= 50:
		return rgb(222, 165, 64)
	default:
		return rgb(96, 172, 114)
	}
}

func (a *App) segments() []seg {
	a.mu.Lock()
	u, err, fetching := a.usage, a.lastErr, a.fetching
	a.mu.Unlock()
	th := a.th
	acc := a.cfg.active()
	if acc == nil {
		return []seg{{text: "Claude usage: click to add account", color: th.text}}
	}
	if u == nil {
		if acc.Web && (err == errAuth || a.webNeedSignIn) {
			return []seg{{text: "Claude: click to sign in", color: th.text}}
		}
		if err != nil {
			msg := "can't load usage"
			switch {
			case err == errNoWebView2:
				msg = "WebView2 missing - click"
			case err == errAuth && acc.Web:
				msg = "click to sign in"
			case err == errAuth:
				msg = "session expired - click to re-add"
			}
			return []seg{{text: "! ", color: rgb(222, 165, 64)}, {text: msg, color: th.text}}
		}
		_ = fetching
		if acc.Web {
			return []seg{{text: "Claude: signing in...", color: th.dim}}
		}
		return []seg{{text: "Claude usage...", color: th.dim}}
	}
	var out []seg
	if a.hover {
		if len(a.cfg.Accounts) > 1 {
			out = append(out, seg{text: acc.Name + "   ", color: th.dim})
		}
		for i, key := range []string{"five_hour", "seven_day"} {
			l := u.get(key)
			if l == nil {
				continue
			}
			var gap int32
			if i > 0 && len(out) > 0 {
				gap = 12
			}
			out = append(out, seg{text: l.Label + " resets ", color: th.dim, gapL: gap}, seg{text: formatReset(l), color: th.text})
		}
		if err != nil {
			out = append(out, seg{text: "  (stale)", color: rgb(222, 165, 64)})
		}
		return out
	}
	n := 0
	for _, key := range []string{"five_hour", "seven_day"} {
		l := u.get(key)
		if l == nil {
			continue
		}
		var gap int32
		if n > 0 {
			gap = 12
		}
		out = append(out,
			seg{text: l.Label, color: th.dim, gapL: gap},
			seg{bar: true, frac: l.Util / 100, fill: usageColor(l.Util), gapL: 6},
			seg{text: fmt.Sprintf("%d%%", int(math.Round(l.Util))), color: th.text, gapL: 6})
		n++
	}
	if n == 0 && len(u.Limits) > 0 {
		l := u.Limits[0]
		out = append(out, seg{text: fmt.Sprintf("%s %d%%", l.Label, int(math.Round(l.Util))), color: th.text})
	}
	if err != nil {
		out = append(out, seg{text: "!", color: rgb(222, 165, 64), gapL: 8})
	}
	return out
}

func (a *App) ensureFont() {
	if a.font == 0 || a.fontScale != a.scale {
		if a.font != 0 {
			pDeleteObject.Call(a.font)
		}
		a.font = makeFont(int32(math.Round(12*a.scale)), 600, 5 /*CLEARTYPE*/)
		a.fontScale = a.scale
	}
}

func (a *App) layout(hdc uintptr, segs []seg) (int32, []int32) {
	s := a.scale
	x := int32(10 * s)
	xs := make([]int32, len(segs))
	for i, sg := range segs {
		x += int32(float64(sg.gapL) * s)
		xs[i] = x
		if sg.bar {
			x += int32(30 * s)
		} else {
			x += textExtent(hdc, sg.text).CX
		}
	}
	return x + int32(10*s), xs
}

func (a *App) measure() (int32, int32) {
	a.ensureFont()
	dc, _, _ := pGetDC.Call(a.overlay)
	old, _, _ := pSelectObject.Call(dc, a.font)
	w, _ := a.layout(dc, a.segments())
	pSelectObject.Call(dc, old)
	pReleaseDC.Call(a.overlay, dc)
	return w, int32(math.Round(24 * a.scale))
}

func fillRoundRect(dc uintptr, l, t, r, b, rad int32, color uint32) {
	rgn, _, _ := pCreateRoundRectRgn.Call(uintptr(l), uintptr(t), uintptr(r+1), uintptr(b+1), uintptr(rad), uintptr(rad))
	br, _, _ := pCreateSolidBrush.Call(uintptr(color))
	pFillRgn.Call(dc, rgn, br)
	pDeleteObject.Call(br)
	pDeleteObject.Call(rgn)
}

func (a *App) paint(hwnd uintptr) {
	var ps PAINTSTRUCT
	hdc, _, _ := pBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	defer pEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	var rc RECT
	pGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
	w, h := rc.Right, rc.Bottom
	if w <= 0 || h <= 0 {
		return
	}
	mem, _, _ := pCreateCompatibleDC.Call(hdc)
	bmp, _, _ := pCreateCompatibleBitmap.Call(hdc, uintptr(w), uintptr(h))
	oldBmp, _, _ := pSelectObject.Call(mem, bmp)

	key, _, _ := pCreateSolidBrush.Call(keyColor)
	pFillRect.Call(mem, uintptr(unsafe.Pointer(&rc)), key)
	pDeleteObject.Call(key)
	fillRoundRect(mem, 0, 0, w-1, h-1, h, a.th.bg)

	a.ensureFont()
	oldFont, _, _ := pSelectObject.Call(mem, a.font)
	pSetBkMode.Call(mem, TRANSPARENT)
	segs := a.segments()
	_, xs := a.layout(mem, segs)
	s := a.scale
	for i, sg := range segs {
		if sg.bar {
			bw, bh := int32(30*s), int32(math.Max(5, math.Round(6*s)))
			by := (h - bh) / 2
			fillRoundRect(mem, xs[i], by, xs[i]+bw, by+bh, bh, a.th.track)
			f := math.Max(0, math.Min(1, sg.frac))
			if fw := int32(math.Round(float64(bw) * f)); fw > 0 {
				if fw < bh {
					fw = bh
				}
				fillRoundRect(mem, xs[i], by, xs[i]+fw, by+bh, bh, sg.fill)
			}
			continue
		}
		sz := textExtent(mem, sg.text)
		pSetTextColor.Call(mem, uintptr(sg.color))
		textOut(mem, xs[i], (h-sz.CY)/2, sg.text)
	}
	pSelectObject.Call(mem, oldFont)
	pBitBlt.Call(hdc, 0, 0, uintptr(w), uintptr(h), mem, 0, 0, SRCCOPY)
	pSelectObject.Call(mem, oldBmp)
	pDeleteObject.Call(bmp)
	pDeleteDC.Call(mem)
}

func overlayProc(hwnd, msg, wp, lp uintptr) uintptr {
	a := app
	switch msg {
	case WM_PAINT:
		a.paint(hwnd)
		return 0
	case WM_ERASEBKGND:
		return 1
	case WM_MOUSEACTIVATE:
		return MA_NOACTIVATE
	case WM_LBUTTONDOWN:
		a.dragging, a.moved = true, false
		pGetCursorPos.Call(uintptr(unsafe.Pointer(&a.dragStart)))
		offR, offT := a.offsets()
		a.dragOffR, a.dragOffT = *offR, *offT
		pSetCapture.Call(hwnd)
		return 0
	case WM_MOUSEMOVE:
		if a.dragging {
			var p POINT
			pGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
			dx, dy := p.X-a.dragStart.X, p.Y-a.dragStart.Y
			if !a.moved && (abs32(dx) > 3 || abs32(dy) > 3) {
				a.moved = true
			}
			if a.moved {
				offR, offT := a.offsets()
				*offR = a.dragOffR - float64(dx)/a.scale
				*offT = a.dragOffT + float64(dy)/a.scale
				a.reposition()
			}
			return 0
		}
		if !a.tracking {
			tme := TRACKMOUSEEVENT{DwFlags: TME_LEAVE, HwndTrack: hwnd}
			tme.CbSize = uint32(unsafe.Sizeof(tme))
			pTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
			a.tracking = true
		}
		if !a.hover {
			a.hover = true
			a.redrawPill()
		}
		return 0
	case WM_MOUSELEAVE:
		a.tracking = false
		if a.hover && !a.dragging {
			a.hover = false
			a.redrawPill()
		}
		return 0
	case WM_LBUTTONUP:
		wasDrag := a.dragging && a.moved
		a.dragging = false
		pReleaseCapture.Call()
		if wasDrag {
			a.cfg.save()
			return 0
		}
		acc := a.cfg.active()
		a.mu.Lock()
		authErr := a.lastErr == errAuth
		a.mu.Unlock()
		switch {
		case acc != nil && acc.Web && (authErr || a.webNeedSignIn || a.usage == nil):
			a.enableWeb() // opens the sign-in window
		case acc != nil && acc.Web:
			a.refresh()
			pInvalidateRect.Call(hwnd, 0, 0)
		case acc == nil || authErr:
			a.showAddDialog()
		default:
			a.refresh()
			pInvalidateRect.Call(hwnd, 0, 0)
		}
		return 0
	case WM_CAPTURECHANGE:
		if a.dragging {
			a.dragging = false
			if a.moved {
				a.cfg.save()
			}
		}
		return 0
	case WM_RBUTTONUP:
		a.showMenu()
		return 0
	}
	r, _, _ := pDefWindowProcW.Call(hwnd, msg, wp, lp)
	return r
}

func abs32(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}

// ---------------- tray ----------------

func (a *App) makeIcon() uintptr {
	a.mu.Lock()
	u, err := a.usage, a.lastErr
	a.mu.Unlock()
	label, col := "?", rgb(130, 128, 120)
	if u != nil {
		l := u.get("five_hour")
		if l == nil && len(u.Limits) > 0 {
			l = &u.Limits[0]
		}
		if l != nil {
			label = fmt.Sprintf("%d", int(math.Round(l.Util)))
			col = usageColor(l.Util)
		}
	} else if err != nil {
		label, col = "!", rgb(222, 165, 64)
	}
	sz, _, _ := pGetSystemMetrics.Call(SM_CXSMICON)
	if sz == 0 {
		sz = 16
	}
	screen, _, _ := pGetDC.Call(0)
	cdc, _, _ := pCreateCompatibleDC.Call(screen)
	mdc, _, _ := pCreateCompatibleDC.Call(screen)
	cbmp, _, _ := pCreateCompatibleBitmap.Call(screen, sz, sz)
	mbmp, _, _ := pCreateBitmap.Call(sz, sz, 1, 1, 0)
	oc, _, _ := pSelectObject.Call(cdc, cbmp)
	om, _, _ := pSelectObject.Call(mdc, mbmp)
	rc := RECT{0, 0, int32(sz), int32(sz)}
	white, _, _ := pGetStockObject.Call(WHITE_BRUSH)
	black, _, _ := pGetStockObject.Call(BLACK_BRUSH)
	nullPen, _, _ := pGetStockObject.Call(NULL_PEN)

	pFillRect.Call(mdc, uintptr(unsafe.Pointer(&rc)), white)
	pSelectObject.Call(mdc, black)
	pSelectObject.Call(mdc, nullPen)
	pEllipse.Call(mdc, 0, 0, sz+1, sz+1)

	pFillRect.Call(cdc, uintptr(unsafe.Pointer(&rc)), black)
	br, _, _ := pCreateSolidBrush.Call(uintptr(col))
	ob, _, _ := pSelectObject.Call(cdc, br)
	pSelectObject.Call(cdc, nullPen)
	pEllipse.Call(cdc, 0, 0, sz+1, sz+1)
	frac := 0.66
	if len(label) >= 3 {
		frac = 0.5
	}
	font := makeFont(int32(float64(sz)*frac), 700, 4 /*ANTIALIASED*/)
	of, _, _ := pSelectObject.Call(cdc, font)
	pSetBkMode.Call(cdc, TRANSPARENT)
	pSetTextColor.Call(cdc, uintptr(rgb(255, 255, 255)))
	ts := textExtent(cdc, label)
	textOut(cdc, (int32(sz)-ts.CX)/2, (int32(sz)-ts.CY)/2, label)
	pSelectObject.Call(cdc, of)
	pDeleteObject.Call(font)
	pSelectObject.Call(cdc, ob)
	pDeleteObject.Call(br)

	pSelectObject.Call(cdc, oc)
	pSelectObject.Call(mdc, om)
	ii := ICONINFO{FIcon: 1, HbmMask: mbmp, HbmColor: cbmp}
	icon, _, _ := pCreateIconIndirect.Call(uintptr(unsafe.Pointer(&ii)))
	pDeleteObject.Call(cbmp)
	pDeleteObject.Call(mbmp)
	pDeleteDC.Call(cdc)
	pDeleteDC.Call(mdc)
	pReleaseDC.Call(0, screen)
	return icon
}

func (a *App) tooltip() string {
	acc := a.cfg.active()
	if acc == nil {
		return "Claude Usage Bar - right-click to add an account"
	}
	a.mu.Lock()
	u, err := a.usage, a.lastErr
	a.mu.Unlock()
	var b strings.Builder
	b.WriteString("Claude usage")
	if acc.Name != "" {
		b.WriteString(" - " + acc.Name)
	}
	if u != nil {
		for i := range u.Limits {
			l := &u.Limits[i]
			if l.Util == 0 && !l.HasReset && l.Key != "five_hour" && l.Key != "seven_day" {
				continue
			}
			fmt.Fprintf(&b, "\n%s: %d%% (resets %s)", l.Label, int(math.Round(l.Util)), formatReset(l))
		}
	}
	if err != nil {
		b.WriteString("\n! " + err.Error())
	}
	return b.String()
}

func (a *App) updateTray(op uintptr) {
	nid := NOTIFYICONDATAW{HWnd: a.mainHwnd, UID: 1, UFlags: NIF_MESSAGE | NIF_ICON | NIF_TIP, UCallbackMessage: msgTray}
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	var newIcon uintptr
	if op != NIM_DELETE {
		newIcon = a.makeIcon()
		nid.HIcon = newIcon
		tip, _ := syscall.UTF16FromString(a.tooltip())
		if len(tip) > len(nid.SzTip) {
			tip = tip[:len(nid.SzTip)-1]
			tip = append(tip, 0)
		}
		copy(nid.SzTip[:], tip)
	}
	pShellNotifyIconW.Call(op, uintptr(unsafe.Pointer(&nid)))
	if a.trayIcon != 0 {
		pDestroyIcon.Call(a.trayIcon)
	}
	a.trayIcon = newIcon
}

func (a *App) showMenu() {
	m, _, _ := pCreatePopupMenu.Call()
	add := func(menu uintptr, flags uintptr, id int, text string) {
		pAppendMenuW.Call(menu, flags, uintptr(id), up(u16(text)))
	}
	check := func(b bool) uintptr {
		if b {
			return MF_CHECKED
		}
		return 0
	}
	add(m, MF_STRING, idRefresh, "Refresh now")
	add(m, MF_STRING, idOpenUsage, "Open usage page")
	add(m, MF_SEPARATOR, 0, "")

	active := a.cfg.active()

	// Organization switcher (web sign-in): pick which org's usage the pill shows.
	if active != nil && active.Web && len(webOrgs) > 0 {
		org, _, _ := pCreatePopupMenu.Call()
		cur := active.OrgID
		counts := map[string]int{}
		for _, o := range webOrgs {
			counts[orgDisplayName(o.Name)]++
		}
		for i, o := range webOrgs {
			if i >= 100 {
				break
			}
			nm := orgDisplayName(o.Name)
			if nm == "" {
				nm = o.UUID
			}
			if counts[orgDisplayName(o.Name)] > 1 && len(o.UUID) >= 6 {
				nm += "  (" + o.UUID[:6] + ")" // disambiguate same-named orgs
			}
			add(org, MF_STRING|check(o.UUID == cur), idOrgBase+i, strings.ReplaceAll(nm, "&", "&&"))
		}
		pAppendMenuW.Call(m, MF_POPUP, org, up(u16("Organization")))
		add(m, MF_SEPARATOR, 0, "")
	}

	sub, _, _ := pCreatePopupMenu.Call()
	hasWeb := false
	for i, acc := range a.cfg.Accounts {
		name := acc.Name
		if name == "" {
			name = fmt.Sprintf("Account %d", i+1)
		}
		if acc.Web {
			name += "  (sign-in)"
			hasWeb = true
		}
		add(sub, MF_STRING|check(i == a.cfg.Active), idAccountBase+i, strings.ReplaceAll(name, "&", "&&"))
	}
	if len(a.cfg.Accounts) > 0 {
		add(sub, MF_SEPARATOR, 0, "")
	}
	if active != nil && active.Web {
		add(sub, MF_STRING, idWebSignIn, "Open sign-in window")
	}
	if !hasWeb {
		add(sub, MF_STRING, idWebSignIn, "Sign in with browser...")
	}
	add(sub, MF_STRING, idAddAccount, "Add account manually...")
	gr := uintptr(0)
	if active == nil {
		gr = MF_GRAYED
	}
	add(sub, MF_STRING|gr, idRemove, "Remove current account")
	pAppendMenuW.Call(m, MF_POPUP, sub, up(u16("Account")))

	add(m, MF_SEPARATOR, 0, "")
	add(m, MF_STRING|check(a.cfg.ShowOverlay), idOverlay, "Show on Claude title bar")
	add(m, MF_STRING|check(a.cfg.WebApps), idWebApps, "Also show on Claude web app (Edge/Chrome)")
	add(m, MF_STRING, idResetPos, "Reset title bar position")
	add(m, MF_STRING|check(startupEnabled()), idStartup, "Start with Windows")
	add(m, MF_SEPARATOR, 0, "")
	add(m, MF_STRING, idExit, "Exit")

	var p POINT
	pGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
	pSetForegroundWindow.Call(a.mainHwnd)
	cmd, _, _ := pTrackPopupMenu.Call(m, TPM_RETURNCMD|TPM_RIGHTBUTTON|TPM_NONOTIFY, uintptr(p.X), uintptr(p.Y), 0, a.mainHwnd, 0)
	pPostMessageW.Call(a.mainHwnd, 0, 0, 0)
	pDestroyMenu.Call(m)
	a.command(int(cmd))
}

func (a *App) command(id int) {
	switch {
	case id == idRefresh:
		a.refresh()
	case id == idOpenUsage:
		openURL("https://claude.ai/settings/usage")
	case id == idOverlay:
		a.cfg.ShowOverlay = !a.cfg.ShowOverlay
		a.cfg.save()
		a.reposition()
	case id == idResetPos:
		if a.claudeKind == kindWebApp {
			a.cfg.WebOffsetRight, a.cfg.WebOffsetTop = defWebOffsetRight, defWebOffsetTop
		} else {
			a.cfg.OffsetRight, a.cfg.OffsetTop = defOffsetRight, defOffsetTop
		}
		a.cfg.save()
		a.reposition()
	case id == idWebApps:
		a.cfg.WebApps = !a.cfg.WebApps
		a.cfg.save()
		a.pidCache = map[uint32]uint8{}
		a.setClaude(0)
		a.findClaude()
		a.reposition()
	case id == idStartup:
		setStartup(!startupEnabled())
	case id == idAddAccount:
		a.showAddDialog()
	case id == idWebSignIn:
		a.enableWeb()
	case id == idRemove:
		acc := a.cfg.active()
		if acc == nil {
			return
		}
		if messageBox(a.mainHwnd, "Remove "+acc.Name+" from Claude Usage Bar?", "Claude Usage Bar", MB_YESNO|MB_ICONQUESTION) != IDYES {
			return
		}
		i := a.cfg.Active
		a.cfg.Accounts = append(a.cfg.Accounts[:i], a.cfg.Accounts[i+1:]...)
		a.switchAccount(0)
	case id == idExit:
		pDestroyWindow.Call(a.mainHwnd)
	case id >= idOrgBase && id < idOrgBase+len(webOrgs):
		a.selectOrg(webOrgs[id-idOrgBase].UUID)
	case id >= idAccountBase && id < idAccountBase+len(a.cfg.Accounts):
		a.switchAccount(id - idAccountBase)
	}
}

// selectOrg switches which organization's usage the web account shows.
func (a *App) selectOrg(uuid string) {
	acc := a.cfg.active()
	if acc == nil || !acc.Web || acc.OrgID == uuid {
		return
	}
	acc.OrgID = uuid
	for _, o := range webOrgs {
		if o.UUID == uuid {
			acc.Name = orgDisplayName(o.Name)
		}
	}
	a.cfg.save()
	a.mu.Lock()
	a.usage = nil
	a.mu.Unlock()
	a.afterUpdate()
	a.refresh()
}

// enableWeb switches to (or creates) the embedded web sign-in account and opens
// the sign-in window.
func (a *App) enableWeb() {
	for i, acc := range a.cfg.Accounts {
		if acc.Web {
			if i != a.cfg.Active {
				a.switchAccount(i)
			}
			if a.ensureWeb() {
				a.showWebSignIn(true)
			}
			return
		}
	}
	a.cfg.Accounts = append(a.cfg.Accounts, &Account{Name: "My Claude", Web: true, Profile: "default"})
	a.cfg.save()
	a.switchAccount(len(a.cfg.Accounts) - 1)
	if a.ensureWeb() {
		a.showWebSignIn(true)
	}
}

func mainProc(hwnd, msg, wp, lp uintptr) uintptr {
	a := app
	switch msg {
	case msgTray:
		switch lp & 0xFFFF {
		case WM_RBUTTONUP, WM_LBUTTONUP:
			a.showMenu()
		case WM_LBUTTONDBLCLK:
			openURL("https://claude.ai/settings/usage")
		}
		return 0
	case msgUpdated:
		a.afterUpdate()
		return 0
	case msgAccountRes:
		a.onAccountResult()
		return 0
	case WM_TIMER:
		switch wp {
		case timerTrack:
			a.tick++
			if a.tick%60 == 0 {
				a.pidCache = map[uint32]uint8{}
			}
			if a.claude == 0 || a.tick%3 == 0 {
				if a.claude == 0 || !a.isClaudeMain(a.claude) {
					a.setClaude(0)
					a.findClaude()
				}
			}
			a.reposition()
			if a.tick%2 == 0 {
				a.updateTheme()
			}
			if a.tick%30 == 0 { // keep "resets in" text fresh
				a.updateTray(NIM_MODIFY)
			}
		case timerRefresh:
			a.refresh()
		}
		return 0
	case WM_DESTROY:
		pPostQuitMessage.Call(0)
		return 0
	}
	if a.taskbarMsg != 0 && uint32(msg) == a.taskbarMsg {
		a.updateTray(NIM_ADD)
		return 0
	}
	r, _, _ := pDefWindowProcW.Call(hwnd, msg, wp, lp)
	return r
}

// ---------------- add-account dialog ----------------

const addHelp = "Manual sign-in (the menu's \"Sign in with browser\" avoids all of this).\r\n\r\n" +
	"1. Open claude.ai in Chrome or Edge and sign in to that account.\r\n" +
	"2. Press F12 > Application > Cookies > https://claude.ai\r\n" +
	"3. Paste the \"sessionKey\" value (starts with sk-ant-sid) below.\r\n\r\n" +
	"If you get a Cloudflare error, also copy the \"cf_clearance\" cookie and paste\r\n" +
	"both as:  sessionKey=sk-ant-...; cf_clearance=...  (same browser you signed in with).\r\n\r\n" +
	"Stored encrypted for your Windows user, only ever sent to claude.ai."

func (a *App) showAddDialog() {
	if a.dlg != 0 {
		pSetForegroundWindow.Call(a.dlg)
		return
	}
	s := float64(dpiForWindow(0)) / 96
	W, H := int32(500*s), int32(270*s)
	sw, _, _ := pGetSystemMetrics.Call(SM_CXSCREEN)
	sh, _, _ := pGetSystemMetrics.Call(SM_CYSCREEN)
	x, y := (int32(sw)-W)/2, (int32(sh)-H)/2
	a.dlg, _, _ = pCreateWindowExW.Call(WS_EX_DLGMODAL|WS_EX_TOPMOST, up(u16("ClaudeUsageBarDialog")),
		up(u16("Claude Usage Bar - add account")), WS_POPUP|WS_CAPTION|WS_SYSMENU|WS_VISIBLE,
		uintptr(x), uintptr(y), uintptr(W), uintptr(H), 0, 0, a.hInst, 0)
	var rc RECT
	pGetClientRect.Call(a.dlg, uintptr(unsafe.Pointer(&rc)))
	cw, ch := rc.Right, rc.Bottom
	m := int32(14 * s)
	if a.dialogFont != 0 {
		pDeleteObject.Call(a.dialogFont)
	}
	a.dialogFont = makeFont(int32(math.Round(12*s)), 400, 5)
	child := func(exStyle uintptr, class, text string, style uintptr, x, y, w, h int32, id int) uintptr {
		hw, _, _ := pCreateWindowExW.Call(exStyle, up(u16(class)), up(u16(text)), WS_CHILD|WS_VISIBLE|style,
			uintptr(x), uintptr(y), uintptr(w), uintptr(h), a.dlg, uintptr(id), a.hInst, 0)
		pSendMessageW.Call(hw, WM_SETFONT, a.dialogFont, 1)
		return hw
	}
	bh, bw := int32(28*s), int32(90*s)
	child(0, "STATIC", addHelp, 0, m, m, cw-2*m, int32(110*s), 0)
	a.dlgEdit = child(WS_EX_CLIENTEDGE, "EDIT", "", WS_TABSTOP|ES_AUTOHSCROLL, m, m+int32(118*s), cw-2*m, int32(26*s), 10)
	child(0, "BUTTON", "Add", WS_TABSTOP|BS_DEFPUSHBUTTON, cw-m-2*bw-int32(8*s), ch-m-bh, bw, bh, IDOK)
	child(0, "BUTTON", "Cancel", WS_TABSTOP, cw-m-bw, ch-m-bh, bw, bh, IDCANCEL)
	pSetForegroundWindow.Call(a.dlg)
	pSetFocus.Call(a.dlgEdit)
}

func dialogProc(hwnd, msg, wp, lp uintptr) uintptr {
	a := app
	switch msg {
	case WM_COMMAND:
		switch loword(wp) {
		case IDOK:
			key := normalizeManualInput(windowText(a.dlgEdit))
			if key == "" {
				messageBox(hwnd, "Please paste your sessionKey first.", "Claude Usage Bar", MB_ICONINFORMATION)
				return 0
			}
			pDestroyWindow.Call(hwnd)
			go func() {
				o, err := fetchPrimaryOrg(cred{cookie: cookieHeader(key)})
				a.mu.Lock()
				a.pending = &accountResult{key: key, org: o, err: err}
				a.mu.Unlock()
				pPostMessageW.Call(a.mainHwnd, msgAccountRes, 0, 0)
			}()
		case IDCANCEL:
			pDestroyWindow.Call(hwnd)
		}
		return 0
	case WM_CLOSE:
		pDestroyWindow.Call(hwnd)
		return 0
	case WM_DESTROY:
		a.dlg, a.dlgEdit = 0, 0
		return 0
	}
	r, _, _ := pDefWindowProcW.Call(hwnd, msg, wp, lp)
	return r
}

func (a *App) onAccountResult() {
	a.mu.Lock()
	res := a.pending
	a.pending = nil
	a.mu.Unlock()
	if res == nil {
		return
	}
	if res.err != nil {
		msg := "Couldn't verify that sessionKey:\n\n" + res.err.Error()
		if res.err == errAuth {
			msg = "That sessionKey was rejected by claude.ai. Make sure you copied the whole value of the \"sessionKey\" cookie while signed in."
		}
		messageBox(0, msg, "Claude Usage Bar", MB_ICONERROR)
		a.showAddDialog()
		return
	}
	name := orgDisplayName(res.org.Name)
	for i, acc := range a.cfg.Accounts {
		if acc.OrgID == res.org.UUID {
			acc.key, acc.Name = res.key, name
			a.cfg.save()
			a.switchAccount(i)
			return
		}
	}
	a.cfg.Accounts = append(a.cfg.Accounts, &Account{Name: name, OrgID: res.org.UUID, key: res.key})
	a.cfg.save()
	a.switchAccount(len(a.cfg.Accounts) - 1)
}
