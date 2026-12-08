//go:build windows

// Detection of installed web-app (PWA) windows. Chromium browsers run app windows
// in the same process and window class as ordinary browser windows; what sets
// them apart is the per-window AppUserModelID; see isWebAppID for its forms.
package main

import (
	"strings"
	"unsafe"
)

var (
	pSHGetPropertyStoreForWindow = shell32.NewProc("SHGetPropertyStoreForWindow")

	// IID_IPropertyStore {886D8EEB-8CF2-4446-8D02-CDBA1DBDCF99}
	iidPropertyStore = [16]byte{0xEB, 0x8E, 0x6D, 0x88, 0xF2, 0x8C, 0x46, 0x44, 0x8D, 0x02, 0xCD, 0xBA, 0x1D, 0xBD, 0xCF, 0x99}

	// The COM calls below take pointers. These live in globals (never moved by
	// the Go runtime) and are only touched on the UI thread.
	pkeyAppID   propertyKey
	appIDVar    propVariant
	appIDStore  uintptr
	appIDComIni bool
)

// propVariant is PROPVARIANT's 64-bit layout: VARTYPE, 3 reserved WORDs, then a
// 16-byte union (only its first pointer is read here).
type propVariant struct {
	vt  uint16
	_   [3]uint16
	ptr uintptr
	_   uintptr
}

type propertyKey struct {
	fmtid [16]byte
	pid   uint32
}

func init() {
	// PKEY_AppUserModel_ID {9F4C2855-9F79-4B39-A8D0-E1D42DE1D5F3}, 5
	pkeyAppID = propertyKey{
		fmtid: [16]byte{0x55, 0x28, 0x4C, 0x9F, 0x79, 0x9F, 0x39, 0x4B, 0xA8, 0xD0, 0xE1, 0xD4, 0x2D, 0xE1, 0xD5, 0xF3},
		pid:   5,
	}
}

const (
	vtLPWSTR             = 31
	idxPropStoreGetValue = 5 // IUnknown(3) + GetCount, GetAt
)

// windowAppID returns the explicit AppUserModelID set on a window, or "".
func windowAppID(hwnd uintptr) string {
	if pSHGetPropertyStoreForWindow.Find() != nil {
		return ""
	}
	if !appIDComIni {
		pCoInitializeEx.Call(0, 2) // COINIT_APARTMENTTHREADED; S_FALSE if already done
		appIDComIni = true
	}
	appIDStore = 0
	hr, _, _ := pSHGetPropertyStoreForWindow.Call(hwnd,
		uintptr(unsafe.Pointer(&iidPropertyStore)), uintptr(unsafe.Pointer(&appIDStore)))
	if int32(hr) < 0 || appIDStore == 0 {
		return ""
	}
	defer comCall(appIDStore, 2) // Release

	appIDVar = propVariant{}
	hr = comCall(appIDStore, idxPropStoreGetValue,
		uintptr(unsafe.Pointer(&pkeyAppID)), uintptr(unsafe.Pointer(&appIDVar)))
	if int32(hr) < 0 {
		return ""
	}
	p := appIDVar.ptr
	if appIDVar.vt != vtLPWSTR || p == 0 {
		return ""
	}
	s := utf16PtrToString(p)
	pCoTaskMemFree.Call(p)
	return s
}

// isWebAppID reports whether an AppUserModelID belongs to an installed
// Chromium web app rather than a regular browser window. Two forms exist:
//   - Chrome (and older Edge): "<browser>._crx_<appId>[.<profile>]"
//   - Edge, which registers each web app as a Windows package:
//     "<PackageFamilyName>!App", e.g. "claude.ai-18877962_4k56vfyhbf6dg!App"
//
// A regular browser window has no AUMID or a plain one ("MSEdge", "Chrome",
// "Chrome.<profile>"), never "_crx_" or a package "!" separator. Callers have
// already limited this to browser processes and Claude-titled windows.
func isWebAppID(id string) bool {
	return strings.Contains(strings.ToLower(id), "._crx_") || strings.Contains(id, "!")
}
