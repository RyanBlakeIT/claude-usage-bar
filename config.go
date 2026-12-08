//go:build windows

package main

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

type Account struct {
	Name         string `json:"name"`
	OrgID        string `json:"orgId"`
	KeyProtected string `json:"sessionKeyProtected"`
	Web          bool   `json:"web,omitempty"`     // sign in via embedded WebView2
	Profile      string `json:"profile,omitempty"` // WebView2 user-data subfolder (per login)
	key          string
}

type Config struct {
	Accounts       []*Account `json:"accounts"`
	Active         int        `json:"active"`
	RefreshSeconds int        `json:"refreshSeconds"`
	ShowOverlay    bool       `json:"showOverlay"`
	OffsetRight    float64    `json:"offsetRight"` // DIPs from Claude window's right edge to the pill's right edge
	OffsetTop      float64    `json:"offsetTop"`   // DIPs from Claude window's top edge
	Theme          string     `json:"theme"`       // auto | dark | light
	TargetProcess  string     `json:"targetProcess"`
	WebApps        bool       `json:"webApps"`        // also attach to claude.ai installed as a web app
	WebAppBrowsers []string   `json:"webAppBrowsers"` // browser processes whose web-app windows are checked
	WebOffsetRight float64    `json:"webOffsetRight"` // like offsetRight/offsetTop, for web-app windows
	WebOffsetTop   float64    `json:"webOffsetTop"`
	UserAgent      string     `json:"userAgent"`
	WebView2Loader string     `json:"webview2Loader,omitempty"` // cached path to a WebView2Loader.dll
	DebugLog       bool       `json:"debugLog,omitempty"`       // write a diagnostic log (webview.log) next to config.json
}

const (
	defOffsetRight = 150
	defOffsetTop   = 6
	// Edge/Chrome app windows keep their "..." menu and extension icons left of
	// the caption buttons, so the pill sits further in by default.
	defWebOffsetRight = 230
	defWebOffsetTop   = 5
)

var defWebAppBrowsers = []string{"msedge.exe", "chrome.exe"}

func configPath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = "."
	}
	return filepath.Join(dir, "ClaudeUsageBar", "config.json")
}

func loadConfig() *Config {
	c := &Config{RefreshSeconds: 120, ShowOverlay: true, OffsetRight: defOffsetRight,
		OffsetTop: defOffsetTop, Theme: "auto", TargetProcess: "claude.exe",
		WebApps: true, WebOffsetRight: defWebOffsetRight, WebOffsetTop: defWebOffsetTop}
	if b, err := os.ReadFile(configPath()); err == nil {
		json.Unmarshal(b, c)
	}
	if c.RefreshSeconds < 30 {
		c.RefreshSeconds = 30
	}
	if c.TargetProcess == "" {
		c.TargetProcess = "claude.exe"
	}
	if len(c.WebAppBrowsers) == 0 {
		c.WebAppBrowsers = append([]string(nil), defWebAppBrowsers...)
	}
	var keep []*Account
	for _, a := range c.Accounts {
		if a == nil {
			continue
		}
		if enc, err := base64.StdEncoding.DecodeString(a.KeyProtected); err == nil {
			if plain, err := dpapi(pCryptUnprotectData, enc); err == nil {
				a.key = string(plain)
			}
		}
		keep = append(keep, a)
	}
	c.Accounts = keep
	if c.Active < 0 || c.Active >= len(c.Accounts) {
		c.Active = 0
	}
	return c
}

func (c *Config) save() {
	for _, a := range c.Accounts {
		if a.key != "" {
			if enc, err := dpapi(pCryptProtectData, []byte(a.key)); err == nil {
				a.KeyProtected = base64.StdEncoding.EncodeToString(enc)
			}
		}
	}
	p := configPath()
	os.MkdirAll(filepath.Dir(p), 0o700)
	b, _ := json.MarshalIndent(c, "", "  ")
	tmp := p + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		os.Rename(tmp, p)
	}
}

func (c *Config) active() *Account {
	if c.Active >= 0 && c.Active < len(c.Accounts) {
		return c.Accounts[c.Active]
	}
	return nil
}

// ---- Start with Windows (HKCU\...\Run) ----

const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`
const runValue = "ClaudeUsageBar"
const hkcu = 0x80000001

func openRunKey() uintptr {
	var h uintptr
	r, _, _ := pRegOpenKeyExW.Call(hkcu, up(u16(runKey)), 0, 0x0002|0x0001 /*SET|QUERY*/, uintptr(unsafe.Pointer(&h)))
	if r != 0 {
		return 0
	}
	return h
}

func startupEnabled() bool {
	h := openRunKey()
	if h == 0 {
		return false
	}
	defer pRegCloseKey.Call(h)
	r, _, _ := pRegQueryValueExW.Call(h, up(u16(runValue)), 0, 0, 0, 0)
	return r == 0
}

func setStartup(on bool) {
	h := openRunKey()
	if h == 0 {
		return
	}
	defer pRegCloseKey.Call(h)
	if !on {
		pRegDeleteValueW.Call(h, up(u16(runValue)))
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	val := `"` + strings.TrimSpace(exe) + `"`
	w, _ := syscall.UTF16FromString(val)
	pRegSetValueExW.Call(h, up(u16(runValue)), 0, 1 /*REG_SZ*/, uintptr(unsafe.Pointer(&w[0])), uintptr(len(w)*2))
}
