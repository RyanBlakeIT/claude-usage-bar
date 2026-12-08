//go:build windows

// Embedded Edge WebView2 sign-in. This hosts claude.ai in an in-process WebView2
// control: the user signs in once, and usage is fetched from inside the page
// (same-origin), so login and Cloudflare are handled by a real browser engine and
// no cookies are ever copied out. All COM calls run on the UI thread (the
// message-loop thread).
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var (
	ole32           = syscall.NewLazyDLL("ole32.dll")
	pCoInitializeEx = ole32.NewProc("CoInitializeEx")
	pCoTaskMemFree  = ole32.NewProc("CoTaskMemFree")

	pwvCreate     uintptr // address of the environment-creation entry point
	wvRuntimeDir  string  // runtime version folder (has msedgewebview2.exe)
	webviewLoaded bool
)

// wvLog appends a diagnostic line to %APPDATA%\ClaudeUsageBar\webview.log when
// debugLog is enabled (config "debugLog": true).
var debugLog bool

func wvLog(format string, a ...any) {
	if !debugLog {
		return
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return
	}
	p := filepath.Join(dir, "ClaudeUsageBar", "webview.log")
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, time.Now().Format("15:04:05")+" "+format+"\n", a...)
}

const ptrSize = unsafe.Sizeof(uintptr(0))

// comCall invokes method #idx in obj's vtable (0=QueryInterface,1=AddRef,2=Release,...).
func comCall(obj uintptr, idx int, args ...uintptr) uintptr {
	if obj == 0 {
		return 0x80004003 // E_POINTER
	}
	vtbl := *(*uintptr)(unsafe.Pointer(obj))
	fn := *(*uintptr)(unsafe.Pointer(vtbl + uintptr(idx)*ptrSize))
	all := make([]uintptr, 0, len(args)+1)
	all = append(all, obj)
	all = append(all, args...)
	r, _, _ := syscall.SyscallN(fn, all...)
	return r
}

// ---- Go-implemented COM callback objects (QueryInterface/AddRef/Release/Invoke) ----

type comHandler struct {
	vtbl   uintptr
	invoke func(args ...uintptr) uintptr
}

// Keep handlers and their vtables alive for the process lifetime: WebView2 holds
// raw pointers to them, and the GC can't see a uintptr, so these real references
// must persist.
var handlerKeepAlive []*comHandler
var handlerVtbls [][]uintptr

// qiStub answers QueryInterface for our callback objects. It accepts IUnknown,
// IAgileObject (no methods) and the handler's own IID, but refuses COM
// infrastructure interfaces (IMarshal etc., all of the form
// xxxxxxxx-0000-0000-C000-000000000046) and INoMarshal, since our objects
// don't implement their methods.
var iidAgile = [16]byte{0x94, 0x2b, 0xea, 0x94, 0xcc, 0xe9, 0xe0, 0x49, 0xc0, 0xff, 0xee, 0x64, 0xca, 0x8f, 0x5b, 0x90}
var iidNoMarshal = [16]byte{0x1b, 0x69, 0xc8, 0xec, 0xdb, 0xc1, 0xc0, 0x4d, 0x85, 0x5e, 0x65, 0xf6, 0xc5, 0x51, 0xaf, 0x49}
var comInfraTail = [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}

func qiStub(this, riid, ppv uintptr) uintptr {
	ok := true
	if riid != 0 {
		b := *(*[16]byte)(unsafe.Pointer(riid))
		var tail [8]byte
		copy(tail[:], b[8:])
		isInfra := tail == comInfraTail && b[4] == 0 && b[5] == 0 && b[6] == 0 && b[7] == 0
		if b == iidNoMarshal || (isInfra && b != iidUnknown) {
			ok = false
		}
		_ = iidAgile
	}
	if riid != 0 {
		b := *(*[16]byte)(unsafe.Pointer(riid))
		wvLog("handler QI %02x%02x%02x%02x-%02x%02x ok=%v", b[3], b[2], b[1], b[0], b[5], b[4], ok)
	}
	if !ok {
		if ppv != 0 {
			*(*uintptr)(unsafe.Pointer(ppv)) = 0
		}
		return 0x80004002 // E_NOINTERFACE
	}
	if ppv != 0 {
		*(*uintptr)(unsafe.Pointer(ppv)) = this
	}
	return 0 // S_OK
}
func refStub(this uintptr) uintptr { return 1 }

// GUIDs (in-memory byte order) for the environment-options object's QueryInterface.
var iidUnknown = [16]byte{0, 0, 0, 0, 0, 0, 0, 0, 0xC0, 0, 0, 0, 0, 0, 0, 0x46}
var iidEnvOptions = [16]byte{0xa8, 0x08, 0xde, 0x2f, 0x9a, 0x1e, 0x66, 0x47, 0x8c, 0x05, 0x95, 0xa9, 0xce, 0xb9, 0xd1, 0xc5}

// qiOptions only claims IUnknown and the base ICoreWebView2EnvironmentOptions, so
// a newer runtime won't call higher-version methods we don't implement.
func qiOptions(this, riid, ppv uintptr) uintptr {
	if riid != 0 {
		b := *(*[16]byte)(unsafe.Pointer(riid))
		wvLog("opt QI %02x%02x%02x%02x-%02x%02x-%02x%02x", b[0], b[1], b[2], b[3], b[4], b[5], b[6], b[7])
		if b == iidUnknown || b == iidEnvOptions {
			if ppv != 0 {
				*(*uintptr)(unsafe.Pointer(ppv)) = this
			}
			return 0 // S_OK
		}
	}
	if ppv != 0 {
		*(*uintptr)(unsafe.Pointer(ppv)) = 0
	}
	return 0x80004002 // E_NOINTERFACE
}

var pCoTaskMemAlloc = ole32.NewProc("CoTaskMemAlloc")

// coStr returns a CoTaskMemAlloc'd, null-terminated UTF-16 copy of s (the caller
// frees it with CoTaskMemFree, per COM getter convention).
func coStr(s string) uintptr {
	w, _ := syscall.UTF16FromString(s) // includes trailing null
	n := len(w) * 2
	p, _, _ := pCoTaskMemAlloc.Call(uintptr(n))
	if p == 0 {
		return 0
	}
	for i, c := range w {
		*(*uint16)(unsafe.Pointer(p + uintptr(i)*2)) = c
	}
	return p
}

// makeEnvOptions builds an ICoreWebView2EnvironmentOptions object with default
// values. The internal creation export requires a non-null options pointer.
func makeEnvOptions() uintptr {
	getStr := func(name, val string) uintptr {
		return syscall.NewCallback(func(this, out uintptr) uintptr {
			wvLog("opt get_%s", name)
			if out != 0 {
				*(*uintptr)(unsafe.Pointer(out)) = coStr(val)
			}
			return 0
		})
	}
	putAny := func(name string) uintptr {
		return syscall.NewCallback(func(this, v uintptr) uintptr {
			wvLog("opt put_%s", name)
			return 0
		})
	}
	// Pad the vtable so any method a newer runtime calls lands on a safe stub
	// (returns E_NOTIMPL) instead of reading past the array and crashing.
	notImpl := syscall.NewCallback(func(this, a, b, c, d uintptr) uintptr {
		wvLog("opt notimpl slot called")
		return 0x80004001 // E_NOTIMPL
	})
	vt := make([]uintptr, 64)
	for i := range vt {
		vt[i] = notImpl
	}
	vt[0] = syscall.NewCallback(qiOptions)
	vt[1] = syscall.NewCallback(refStub)
	vt[2] = syscall.NewCallback(refStub)
	vt[3] = getStr("AdditionalBrowserArguments", "")
	vt[4] = putAny("AdditionalBrowserArguments")
	vt[5] = getStr("Language", "")
	vt[6] = putAny("Language")
	vt[7] = getStr("TargetCompatibleBrowserVersion", "86.0.616.0")
	vt[8] = putAny("TargetCompatibleBrowserVersion")
	vt[9] = syscall.NewCallback(func(this, out uintptr) uintptr { // get_AllowSingleSignOn...
		wvLog("opt get_AllowSSO")
		if out != 0 {
			*(*int32)(unsafe.Pointer(out)) = 0
		}
		return 0
	})
	vt[10] = putAny("AllowSingleSignOn")
	handlerVtbls = append(handlerVtbls, vt)
	obj := &struct{ vtbl uintptr }{vtbl: uintptr(unsafe.Pointer(&vt[0]))}
	keepObjs = append(keepObjs, obj)
	return uintptr(unsafe.Pointer(obj))
}

// newHandler builds a COM object whose Invoke dispatches to fn. nArgs is how many
// args (after `this`) Invoke receives; fn gets them as a slice.
var handlerSeq int

func newHandler(fn func(args ...uintptr) uintptr) uintptr {
	handlerSeq++
	id := handlerSeq
	h := &comHandler{invoke: fn}
	// vtable: QueryInterface, AddRef, Release, Invoke
	vt := make([]uintptr, 4)
	vt[0] = syscall.NewCallback(qiStub)
	vt[1] = syscall.NewCallback(refStub)
	vt[2] = syscall.NewCallback(refStub)
	vt[3] = syscall.NewCallback(func(this uintptr, a, b, c, d uintptr) (ret uintptr) {
		defer func() {
			if r := recover(); r != nil {
				wvLog("PANIC in handler: %v", r)
				ret = 0
			}
		}()
		wvLog("handler #%d invoke", id)
		ret = h.invoke(a, b, c, d)
		wvLog("handler #%d done", id)
		return ret
	})
	handlerKeepAlive = append(handlerKeepAlive, h)
	handlerVtbls = append(handlerVtbls, vt) // keep the backing array alive
	h.vtbl = uintptr(unsafe.Pointer(&vt[0]))
	// The object is a pointer to its vtable pointer.
	obj := &struct{ vtbl uintptr }{vtbl: h.vtbl}
	keepObjs = append(keepObjs, obj)
	return uintptr(unsafe.Pointer(obj))
}

var keepObjs []*struct{ vtbl uintptr }

// WebView2 vtable indices (from the stable ICoreWebView2* interfaces).
const (
	// ICoreWebView2Environment
	idxEnvCreateController = 3
	// ICoreWebView2Controller
	idxCtlPutIsVisible   = 4
	idxCtlPutBounds      = 6
	idxCtlClose          = 24
	idxCtlGetCoreWebView = 25
	// ICoreWebView2
	idxWebNavigate              = 5
	idxWebAddNavigationComplete = 15
	idxWebExecuteScript         = 29
	idxWebAddWebMessageRecv     = 34
	// ICoreWebView2WebMessageReceivedEventArgs
	idxArgsTryGetString = 5
)

// WebView manages the embedded browser lifecycle on the UI thread.
type WebView struct {
	host        uintptr // host window
	env         uintptr
	controller  uintptr
	core        uintptr
	ready       bool
	navDone     bool
	visible     bool
	scriptStub  uintptr // ExecuteScript completion handler (ignored result)
	onUsageJSON func(orgName string, usage []byte, ok bool, errStr string)
	pendingOrg  string
}

// versionLess reports whether dotted version a < b (numeric field compare).
func versionLess(a, b string) bool {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(as) || i < len(bs); i++ {
		var x, y int
		if i < len(as) {
			x = atoiSafe(as[i])
		}
		if i < len(bs) {
			y = atoiSafe(bs[i])
		}
		if x != y {
			return x < y
		}
	}
	return false
}

func atoiSafe(s string) int {
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			break
		}
		n = n*10 + int(c-'0')
	}
	return n
}

// findWebView2Runtime returns (versionFolder, embeddedBrowserDLL) for the newest
// installed WebView2 runtime, or ("","") if none is found.
func findWebView2Runtime() (string, string) {
	var roots []string
	for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles", "ProgramW6432", "LOCALAPPDATA"} {
		if b := os.Getenv(env); b != "" {
			roots = append(roots, filepath.Join(b, "Microsoft", "EdgeWebView", "Application"))
		}
	}
	var bestVer, bestDir, bestDLL string
	for _, root := range roots {
		entries, err := os.ReadDir(root)
		if err != nil {
			wvLog("scan %s: %v", root, err)
			continue
		}
		wvLog("scan %s: %d entries", root, len(entries))
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			v := e.Name()
			dll := filepath.Join(root, v, "EBWebView", archDir, "EmbeddedBrowserWebView.dll")
			if _, err := os.Stat(dll); err != nil {
				continue
			}
			if bestVer == "" || versionLess(bestVer, v) {
				bestVer, bestDir, bestDLL = v, filepath.Join(root, v), dll
			}
		}
	}
	return bestDir, bestDLL
}

// exeDirLoader returns a WebView2Loader.dll bundled next to our exe, if present.
func exeDirLoader() string {
	if exe, err := os.Executable(); err == nil {
		p := filepath.Join(filepath.Dir(exe), "WebView2Loader.dll")
		if _, e := os.Stat(p); e == nil {
			return p
		}
	}
	return ""
}

// findLoaderOnDisk searches likely locations for any WebView2Loader.dll (many
// apps - Office especially - bundle it). Returns the first path found, within a
// time budget. Runs as the user, so no sandbox restrictions apply.
func findLoaderOnDisk() string {
	// High-probability exact locations first (fast).
	var quick []string
	for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)", "ProgramW6432"} {
		b := os.Getenv(env)
		if b == "" {
			continue
		}
		for _, sub := range []string{
			`Microsoft Office\root\Office16`,
			`Microsoft Office\root\Client`,
			`Microsoft\Edge\Application`,
			`Microsoft OneDrive`,
			`PowerToys`,
			`Microsoft VS Code`,
		} {
			quick = append(quick, filepath.Join(b, sub, "WebView2Loader.dll"))
		}
	}
	if la := os.Getenv("LOCALAPPDATA"); la != "" {
		quick = append(quick,
			filepath.Join(la, `Programs\Microsoft VS Code\WebView2Loader.dll`),
			filepath.Join(la, `Microsoft\OneDrive\WebView2Loader.dll`))
	}
	for _, p := range quick {
		if st, err := os.Stat(p); err == nil && !st.IsDir() && loaderArchOK(p) {
			wvLog("loader quick-hit %s", p)
			return p
		}
	}
	// Bounded recursive sweep of the main app roots, newest-first budget.
	deadline := time.Now().Add(6 * time.Second)
	var found string
	roots := []string{}
	for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)", "ProgramW6432", "LOCALAPPDATA"} {
		if b := os.Getenv(env); b != "" {
			roots = append(roots, b)
		}
	}
	stop := fmt.Errorf("stop")
	for _, root := range roots {
		filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil || found != "" {
				if found != "" {
					return stop
				}
				return filepath.SkipDir
			}
			if time.Now().After(deadline) {
				return stop
			}
			if !d.IsDir() && strings.EqualFold(d.Name(), "WebView2Loader.dll") {
				if !loaderArchOK(p) {
					return nil // another architecture's loader; keep looking
				}
				found = p
				return stop
			}
			// Keep the walk shallow-ish to stay within budget.
			if d.IsDir() {
				if depthOf(root, p) > 6 {
					return filepath.SkipDir
				}
			}
			return nil
		})
		if found != "" {
			break
		}
	}
	if found != "" {
		wvLog("loader sweep-hit %s", found)
	}
	return found
}

// loaderArchOK reports whether the DLL at p is built for this process's
// architecture, by reading the Machine field of its PE header. A loader for the
// wrong architecture (e.g. an x64 one found on an ARM64 PC) would only fail in
// LoadLibrary, so it is skipped rather than picked and cached.
func loaderArchOK(p string) bool {
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	var hdr [4]byte
	if _, err := f.ReadAt(hdr[:], 0x3C); err != nil { // e_lfanew
		return false
	}
	off := int64(uint32(hdr[0]) | uint32(hdr[1])<<8 | uint32(hdr[2])<<16 | uint32(hdr[3])<<24)
	var pe [6]byte // "PE\0\0" + Machine
	if _, err := f.ReadAt(pe[:], off); err != nil {
		return false
	}
	if pe[0] != 'P' || pe[1] != 'E' || pe[2] != 0 || pe[3] != 0 {
		return false
	}
	m := uint16(pe[4]) | uint16(pe[5])<<8
	if m != peMachine {
		wvLog("skip %s: machine 0x%04X, need 0x%04X", p, m, peMachine)
		return false
	}
	return true
}

func depthOf(root, p string) int {
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return 0
	}
	return strings.Count(rel, string(filepath.Separator))
}

// loadLibrary loads a DLL, searching its own folder for dependencies.
func loadLibrary(path string) uintptr {
	const loadWithAlteredSearchPath = 0x8
	h, _, err := pLoadLibraryExW.Call(up(u16(path)), 0, loadWithAlteredSearchPath)
	if h == 0 {
		wvLog("LoadLibraryEx(%s) failed: %v", path, err)
	}
	return h
}

func procAddr(mod uintptr, name string) uintptr {
	b := append([]byte(name), 0)
	a, _, _ := pGetProcAddress.Call(mod, uintptr(unsafe.Pointer(&b[0])))
	return a
}

func loadWebView2() error {
	if webviewLoaded {
		if pwvCreate == 0 {
			return errNoWebView2
		}
		return nil
	}
	webviewLoaded = true
	pCoInitializeEx.Call(0, 2) // COINIT_APARTMENTTHREADED
	wvLog("loadWebView2: start")

	// Resolve the installed runtime folder up front. An older loader DLL can't
	// always auto-locate a newer Evergreen runtime, so this folder is used as an
	// explicit browserExecutableFolder fallback.
	wvRuntimeDir, _ = findWebView2Runtime()
	wvLog("runtime dir=%q", wvRuntimeDir)

	// 1. An official WebView2Loader.dll via the documented, stable API. The DLL
	//    bundled next to the exe wins over everything else (a cached path may point
	//    at an older loader that loads but can't create on a newer runtime).
	candidates := []string{exeDirLoader()}
	if app != nil && app.cfg != nil && app.cfg.WebView2Loader != "" {
		candidates = append(candidates, app.cfg.WebView2Loader)
	}
	candidates = append(candidates, "WebView2Loader.dll")
	tryStable := func(p string) bool {
		if p == "" {
			return false
		}
		mod := loadLibrary(p)
		if mod == 0 {
			return false
		}
		if a := procAddr(mod, "CreateCoreWebView2EnvironmentWithOptions"); a != 0 {
			pwvCreate = a
			wvLog("using stable loader: %s", p)
			if app != nil && app.cfg != nil && p != "WebView2Loader.dll" && p != app.cfg.WebView2Loader {
				app.cfg.WebView2Loader = p
				app.cfg.save()
			}
			return true
		}
		return false
	}
	for _, p := range candidates {
		if tryStable(p) {
			return nil
		}
	}
	if p := findLoaderOnDisk(); p != "" && tryStable(p) {
		return nil
	}

	wvLog("no usable WebView2Loader.dll found")
	return errNoWebView2
}

func webUserDataDir(profile string) string {
	if profile == "" {
		profile = "default"
	}
	// WebView2's user-data folder must be on a reliably local, writable path.
	// %APPDATA% (Roaming) is frequently folder-redirected to a network share on
	// managed machines, which WebView2 cannot use (it needs memory-mapped files).
	// %LOCALAPPDATA% is machine-local and never redirected. Fall back to the exe's
	// own folder, then a temp dir.
	var bases []string
	if b := os.Getenv("LOCALAPPDATA"); b != "" {
		bases = append(bases, b)
	}
	if exe, err := os.Executable(); err == nil {
		bases = append(bases, filepath.Dir(exe))
	}
	if d, err := os.UserConfigDir(); err == nil {
		bases = append(bases, d)
	}
	bases = append(bases, os.TempDir())
	for _, base := range bases {
		p := filepath.Join(base, "ClaudeUsageBar", "WebView2", profile)
		if os.MkdirAll(p, 0o700) == nil {
			// Confirm it's actually writable (redirected shares can fail here).
			test := filepath.Join(p, ".wtest")
			if f, err := os.Create(test); err == nil {
				f.Close()
				os.Remove(test)
				return p
			}
		}
	}
	// Last resort.
	p := filepath.Join(os.TempDir(), "ClaudeUsageBar-WebView2-"+profile)
	os.MkdirAll(p, 0o700)
	return p
}

// start creates the environment -> controller -> core webview, then navigates.
// Everything after creation runs in the completion callbacks.
func (w *WebView) start(profile string) error {
	if err := loadWebView2(); err != nil {
		return err
	}
	if w.host == 0 {
		return errNoWebView2
	}
	udfStr := webUserDataDir(profile)
	exeOK := false
	if wvRuntimeDir != "" {
		_, e := os.Stat(filepath.Join(wvRuntimeDir, "msedgewebview2.exe"))
		exeOK = e == nil
	}
	wvLog("userDataFolder=%q msedgewebview2.exe=%v", udfStr, exeOK)
	udf := u16(udfStr)
	envCb := newHandler(func(a ...uintptr) uintptr {
		// Invoke(this, HRESULT result, ICoreWebView2Environment* env)
		hr, env := a[0], a[1]
		wvLog("env callback hr=0x%08X env=%v", uint32(hr), env != 0)
		if int32(hr) < 0 || env == 0 {
			app.webFailed(int32(hr))
			return 0
		}
		// COM rule: objects handed to a callback are only borrowed. Keep them
		// alive past the callback by taking our own reference.
		comCall(env, 1) // AddRef
		w.env = env
		ctlCb := newHandler(func(b ...uintptr) uintptr {
			hr2, ctl := b[0], b[1]
			wvLog("controller callback hr=0x%08X ctl=%v", uint32(hr2), ctl != 0)
			if int32(hr2) < 0 || ctl == 0 {
				app.webFailed(int32(hr2))
				return 0
			}
			comCall(ctl, 1) // AddRef: we keep the controller beyond this callback
			w.controller = ctl
			var core uintptr
			hrc := comCall(ctl, idxCtlGetCoreWebView, uintptr(unsafe.Pointer(&core)))
			wvLog("get_CoreWebView2 hr=0x%08X core=%v", uint32(hrc), core != 0)
			w.core = core
			if core == 0 {
				app.webFailed(int32(hrc))
				return 0
			}
			w.setupCore()
			return 0
		})
		comCall(env, idxEnvCreateController, w.host, ctlCb)
		return 0
	})
	opts := makeEnvOptions()
	wvLog("calling create: runtimeDir=%q", wvRuntimeDir)
	var r uintptr
	{
		// CreateCoreWebView2EnvironmentWithOptions(
		//   PCWSTR browserExecutableFolder, PCWSTR userDataFolder, options, handler)
		// For an Evergreen runtime the documented call passes NULL and lets the
		// loader auto-detect it. Only fall back to an explicit folder if that fails.
		// Try the plain documented call first (no custom options, auto-detect),
		// then progressively more explicit variants.
		type attempt struct {
			name string
			bf   uintptr
			op   uintptr
		}
		var rtW uintptr
		if wvRuntimeDir != "" {
			rtW = up(u16(wvRuntimeDir))
		}
		tries := []attempt{{"auto,nullopts", 0, 0}, {"auto,opts", 0, opts}}
		if rtW != 0 {
			tries = append(tries, attempt{"explicit,nullopts", rtW, 0}, attempt{"explicit,opts", rtW, opts})
		}
		for _, t := range tries {
			r, _, _ = syscall.SyscallN(pwvCreate, t.bf, up(udf), t.op, envCb)
			wvLog("create(%s) hr=0x%08X", t.name, uint32(r))
			if int32(r) >= 0 {
				break
			}
		}
	}
	if int32(r) < 0 {
		return errNoWebView2
	}
	return nil
}

func (w *WebView) setupCore() {
	// Subscribe to messages the page posts back (our fetch results).
	msgCb := newHandler(func(a ...uintptr) uintptr {
		// Invoke(this, ICoreWebView2* sender, ICoreWebView2WebMessageReceivedEventArgs* args)
		args := a[1]
		wvLog("web message received")
		var pstr uintptr
		if hr := comCall(args, idxArgsTryGetString, uintptr(unsafe.Pointer(&pstr))); int32(hr) >= 0 && pstr != 0 {
			s := utf16PtrToString(pstr)
			pCoTaskMemFree.Call(pstr)
			app.onWebMessage(s)
		}
		return 0
	})
	var tok int64
	hr1 := comCall(w.core, idxWebAddWebMessageRecv, msgCb, uintptr(unsafe.Pointer(&tok)))
	wvLog("add_WebMessageReceived hr=0x%08X", uint32(hr1))

	navCb := newHandler(func(a ...uintptr) uintptr {
		wvLog("navigation completed")
		w.navDone = true
		app.onWebNavDone()
		return 0
	})
	var tok2 int64
	hr2 := comCall(w.core, idxWebAddNavigationComplete, navCb, uintptr(unsafe.Pointer(&tok2)))
	wvLog("add_NavigationCompleted hr=0x%08X", uint32(hr2))

	w.scriptStub = newHandler(func(a ...uintptr) uintptr { return 0 })
	w.ready = true
	w.navigate("https://claude.ai/")
}

func (w *WebView) navigate(url string) {
	if w.core != 0 {
		hr := comCall(w.core, idxWebNavigate, up(u16(url)))
		wvLog("Navigate(%s) hr=0x%08X", url, uint32(hr))
	}
}

func (w *WebView) exec(js string) {
	if w.core != 0 && w.scriptStub != 0 {
		hr := comCall(w.core, idxWebExecuteScript, up(u16(js)), w.scriptStub)
		wvLog("ExecuteScript hr=0x%08X", uint32(hr))
	}
}

func (w *WebView) setVisible(show bool) {
	if w.controller == 0 {
		return
	}
	vis := uintptr(0)
	if show {
		vis = 1
	}
	hr := comCall(w.controller, idxCtlPutIsVisible, vis)
	wvLog("put_IsVisible(%v) hr=0x%08X", show, uint32(hr))
	w.visible = show
}

// setBounds sizes the webview to the host window's client area via
// put_Bounds(RECT), which takes the 16-byte RECT by value. How that crosses the
// call boundary depends on the CPU's calling convention, so rectArgs (in
// arch_amd64.go / arch_arm64.go) produces the right argument words.
func (w *WebView) setBounds(r RECT) {
	if w.controller == 0 {
		return
	}
	hr := comCall(w.controller, idxCtlPutBounds, rectArgs(&r)...)
	wvLog("put_Bounds(%d,%d,%d,%d) hr=0x%08X", r.Left, r.Top, r.Right, r.Bottom, uint32(hr))
}

func utf16PtrToString(p uintptr) string {
	if p == 0 {
		return ""
	}
	var n int
	for {
		c := *(*uint16)(unsafe.Pointer(p + uintptr(n)*2))
		if c == 0 {
			break
		}
		n++
		if n > 1<<20 {
			break
		}
	}
	return syscall.UTF16ToString(unsafe.Slice((*uint16)(unsafe.Pointer(p)), n))
}

// fetchScript builds JS that fetches the org list and one org's usage, then posts
// the result back. If wantOrg is set it uses that org, else the chat-capable one.
func fetchScript(wantOrg string) string {
	want := jsString(wantOrg)
	return `(async()=>{try{
var h={'anthropic-client-platform':'web_claude_ai'};
var r=await fetch('/api/organizations',{headers:h,credentials:'include'});
var orgs=await r.json();
if(!Array.isArray(orgs)){throw new Error('not-authenticated');}
var want=` + want + `;
var org=(want?orgs.find(function(o){return o.uuid===want;}):null)
  ||orgs.find(function(o){return o.capabilities&&o.capabilities.indexOf('chat')>=0;})||orgs[0];
var u=await (await fetch('/api/organizations/'+org.uuid+'/usage',{headers:h,credentials:'include'})).json();
var list=orgs.map(function(o){return {uuid:o.uuid,name:o.name,caps:o.capabilities||[]};});
window.chrome.webview.postMessage(JSON.stringify({ok:true,orgId:org.uuid,orgName:org.name,orgs:list,usage:u}));
}catch(e){window.chrome.webview.postMessage(JSON.stringify({ok:false,error:String(e&&e.message||e)}));}})();`
}

// jsString returns a safe JS string literal for s.
func jsString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"', '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case '\n':
			b.WriteString("\\n")
		case '\r':
			b.WriteString("\\r")
		case '<', '>', '&':
			b.WriteString("\\u00" + hex2(byte(r)))
		default:
			if r < 0x20 {
				b.WriteString("\\u00" + hex2(byte(r)))
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

func hex2(b byte) string {
	const h = "0123456789abcdef"
	return string([]byte{h[b>>4], h[b&0xf]})
}
