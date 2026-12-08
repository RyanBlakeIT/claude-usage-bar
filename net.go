//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// Default user-agent for manual (pasted-cookie) accounts. Cloudflare ties
// cf_clearance to the browser's UA, so it can be overridden with config
// "userAgent" to match the browser the cookie came from.
const defaultUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

var browserUA = defaultUA

// cred carries everything a request needs to authenticate and pass Cloudflare:
// the full Cookie header (sessionKey plus cf_clearance and friends) and a UA
// that matches whatever earned that cf_clearance.
type cred struct {
	cookie string // full "name=value; name=value" header
	ua     string
}

func (c cred) agent() string {
	if c.ua != "" {
		return c.ua
	}
	return browserUA
}

var (
	errAuth       = errors.New("session expired or invalid - re-add this account")
	errBlocked    = errors.New("claude.ai is showing a Cloudflare check - open the Claude app or claude.ai once, then retry")
	errNoWebView2 = errors.New("the Microsoft Edge WebView2 runtime isn't available")
)

// httpGet performs a GET to https://claude.ai<path> using WinHTTP, which uses the
// Windows TLS stack and the system proxy settings.
func httpGet(path string, c cred) (int, []byte, error) {
	ua := c.agent()
	hs, _, err := pWinHttpOpen.Call(up(u16(ua)), 4 /*AUTOMATIC_PROXY*/, 0, 0, 0)
	if hs == 0 {
		hs, _, err = pWinHttpOpen.Call(up(u16(ua)), 0 /*DEFAULT_PROXY*/, 0, 0, 0)
		if hs == 0 {
			return 0, nil, fmt.Errorf("WinHttpOpen: %v", err)
		}
	}
	defer pWinHttpCloseHandle.Call(hs)
	pWinHttpSetTimeouts.Call(hs, 10000, 10000, 20000, 20000)
	// Ask WinHTTP to transparently gunzip/inflate responses (GZIP|DEFLATE).
	var dec uint32 = 3
	pWinHttpSetOption := winhttp.NewProc("WinHttpSetOption")
	pWinHttpSetOption.Call(hs, 118 /*DECOMPRESSION*/, uintptr(unsafe.Pointer(&dec)), 4)

	hc, _, err := pWinHttpConnect.Call(hs, up(u16("claude.ai")), 443, 0)
	if hc == 0 {
		return 0, nil, fmt.Errorf("connect: %v", err)
	}
	defer pWinHttpCloseHandle.Call(hc)

	hr, _, err := pWinHttpOpenRequest.Call(hc, up(u16("GET")), up(u16(path)), 0, 0, 0, 0x00800000 /*SECURE*/)
	if hr == 0 {
		return 0, nil, fmt.Errorf("open request: %v", err)
	}
	defer pWinHttpCloseHandle.Call(hr)

	headers := "Cookie: " + c.cookie + "\r\n" +
		"Accept: */*\r\n" +
		"Accept-Language: en-US,en;q=0.9\r\n" +
		"Referer: https://claude.ai/settings/usage\r\n" +
		"Origin: https://claude.ai\r\n" +
		"sec-ch-ua: \"Chromium\";v=\"131\", \"Not_A Brand\";v=\"24\"\r\n" +
		"sec-ch-ua-mobile: ?0\r\n" +
		"sec-ch-ua-platform: \"Windows\"\r\n" +
		"Sec-Fetch-Dest: empty\r\n" +
		"Sec-Fetch-Mode: cors\r\n" +
		"Sec-Fetch-Site: same-origin\r\n" +
		"anthropic-client-platform: web_claude_ai\r\n"
	if r, _, err := pWinHttpSendRequest.Call(hr, up(u16(headers)), 0xFFFFFFFF, 0, 0, 0, 0); r == 0 {
		return 0, nil, fmt.Errorf("network error: %v", err)
	}
	if r, _, err := pWinHttpReceiveResponse.Call(hr, 0); r == 0 {
		return 0, nil, fmt.Errorf("network error: %v", err)
	}
	var status, size uint32 = 0, 4
	pWinHttpQueryHeaders.Call(hr, 19|0x20000000 /*STATUS_CODE|FLAG_NUMBER*/, 0,
		uintptr(unsafe.Pointer(&status)), uintptr(unsafe.Pointer(&size)), 0)

	var body []byte
	buf := make([]byte, 16384)
	for {
		var n uint32
		r, _, err := pWinHttpReadData.Call(hr, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), uintptr(unsafe.Pointer(&n)))
		if r == 0 {
			return int(status), body, fmt.Errorf("read: %v", err)
		}
		if n == 0 {
			break
		}
		body = append(body, buf[:n]...)
		if len(body) > 4<<20 {
			break
		}
	}
	return int(status), body, nil
}

func getJSON(path string, c cred, out any) error {
	status, body, err := httpGet(path, c)
	if err != nil {
		return err
	}
	low := strings.ToLower(string(body[:min(len(body), 1024)]))
	isChallenge := strings.Contains(low, "<html") &&
		(strings.Contains(low, "just a moment") || strings.Contains(low, "cf-") ||
			strings.Contains(low, "cloudflare") || strings.Contains(low, "challenge"))
	switch {
	case status == 401:
		return errAuth
	case isChallenge:
		return errBlocked
	case status == 403:
		return errAuth
	case status != 200:
		if strings.Contains(low, "<html") {
			return errBlocked
		}
		return fmt.Errorf("claude.ai returned HTTP %d", status)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("unexpected response from claude.ai: %v", err)
	}
	return nil
}

type org struct {
	UUID         string   `json:"uuid"`
	Name         string   `json:"name"`
	Capabilities []string `json:"capabilities"`
}

// fetchPrimaryOrg returns the org whose usage the claude.ai usage page shows.
func fetchPrimaryOrg(c cred) (*org, error) {
	var orgs []org
	if err := getJSON("/api/organizations", c, &orgs); err != nil {
		return nil, err
	}
	if len(orgs) == 0 {
		return nil, errors.New("no organizations found for this account")
	}
	for i := range orgs {
		for _, c := range orgs[i].Capabilities {
			if c == "chat" {
				return &orgs[i], nil
			}
		}
	}
	return &orgs[0], nil
}

type Limit struct {
	Key      string
	Label    string
	Util     float64
	Resets   time.Time
	HasReset bool
}

type Usage struct {
	Limits  []Limit
	Fetched time.Time
}

func (u *Usage) get(key string) *Limit {
	for i := range u.Limits {
		if u.Limits[i].Key == key {
			return &u.Limits[i]
		}
	}
	return nil
}

var limitOrder = []string{"five_hour", "seven_day", "seven_day_opus", "seven_day_sonnet", "seven_day_oauth_apps"}
var limitLabels = map[string]string{
	"five_hour":            "5h",
	"seven_day":            "7d",
	"seven_day_opus":       "7d Opus",
	"seven_day_sonnet":     "7d Sonnet",
	"seven_day_oauth_apps": "7d apps",
}

func fetchUsage(c cred, orgID string) (*Usage, error) {
	var raw map[string]json.RawMessage
	if err := getJSON("/api/organizations/"+orgID+"/usage", c, &raw); err != nil {
		return nil, err
	}
	return parseUsage(raw)
}

// parseUsage turns the usage endpoint's JSON object into a sorted Usage. Shared
// by the HTTP and WebView2 fetch paths.
func parseUsage(raw map[string]json.RawMessage) (*Usage, error) {
	u := &Usage{Fetched: time.Now()}
	for k, v := range raw {
		var w struct {
			Utilization *float64 `json:"utilization"`
			ResetsAt    *string  `json:"resets_at"`
		}
		if json.Unmarshal(v, &w) != nil || w.Utilization == nil {
			continue
		}
		l := Limit{Key: k, Util: *w.Utilization, Label: limitLabels[k]}
		if l.Label == "" {
			l.Label = strings.ReplaceAll(k, "_", " ")
		}
		if w.ResetsAt != nil {
			if t, err := time.Parse(time.RFC3339Nano, *w.ResetsAt); err == nil {
				l.Resets, l.HasReset = t, true
			}
		}
		u.Limits = append(u.Limits, l)
	}
	rank := func(k string) int {
		for i, o := range limitOrder {
			if o == k {
				return i
			}
		}
		return len(limitOrder)
	}
	sort.Slice(u.Limits, func(i, j int) bool {
		ri, rj := rank(u.Limits[i].Key), rank(u.Limits[j].Key)
		if ri != rj {
			return ri < rj
		}
		return u.Limits[i].Key < u.Limits[j].Key
	})
	if len(u.Limits) == 0 {
		return nil, errors.New("usage data not found in response")
	}
	return u, nil
}

func formatReset(l *Limit) string {
	if !l.HasReset {
		return "-"
	}
	d := time.Until(l.Resets)
	if d <= 0 {
		return "now"
	}
	if d < 24*time.Hour {
		h, m := int(d.Hours()), int(d.Minutes())%60
		if h == 0 {
			return fmt.Sprintf("in %dm", m)
		}
		return fmt.Sprintf("in %dh %dm", h, m)
	}
	return l.Resets.Local().Format("Mon 3:04 PM")
}

func cleanSessionKey(s string) string {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "\"'")
	if i := strings.Index(s, "sessionKey="); i >= 0 {
		s = s[i+len("sessionKey="):]
	}
	if i := strings.IndexAny(s, "; \r\n\t"); i >= 0 {
		s = s[:i]
	}
	return s
}

// ---- DPAPI (encrypts the session key so only your Windows user can read it) ----

func dpapi(proc *syscall.LazyProc, data []byte) ([]byte, error) {
	if len(data) == 0 {
		return nil, errors.New("empty")
	}
	in := DATA_BLOB{CbData: uint32(len(data)), PbData: &data[0]}
	var out DATA_BLOB
	r, _, err := proc.Call(uintptr(unsafe.Pointer(&in)), 0, 0, 0, 0, 1 /*UI_FORBIDDEN*/, uintptr(unsafe.Pointer(&out)))
	if r == 0 {
		return nil, err
	}
	defer pLocalFree.Call(uintptr(unsafe.Pointer(out.PbData)))
	return append([]byte(nil), unsafe.Slice(out.PbData, out.CbData)...), nil
}
