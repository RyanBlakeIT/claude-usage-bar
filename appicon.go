//go:build windows

package main

import (
	"syscall"
	"unsafe"
)

var pLoadImageW = user32.NewProc("LoadImageW")

// appIcons loads the "APP" icon group embedded by build.ps1 (go-winres), at the
// system's large and small icon sizes. Both are 0 in a plain `go build` without
// the resource, and Windows then shows its default icon.
func appIcons(hInst uintptr) (big, small uintptr) {
	const imageIcon, smCxIcon = 1, 11 // SM_CXICON
	name, _ := syscall.UTF16PtrFromString("APP")
	load := func(metric uintptr) uintptr {
		sz, _, _ := pGetSystemMetrics.Call(metric)
		h, _, _ := pLoadImageW.Call(hInst, uintptr(unsafe.Pointer(name)), imageIcon, sz, sz, 0)
		return h
	}
	return load(smCxIcon), load(SM_CXSMICON)
}
