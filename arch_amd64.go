//go:build windows && amd64

package main

import "unsafe"

// Folder name of the per-architecture binaries inside a WebView2 runtime install
// (...\EdgeWebView\Application\<ver>\EBWebView\<archDir>).
const archDir = "x64"

// PE machine type a WebView2Loader.dll must have to load into this process.
const peMachine = 0x8664 // IMAGE_FILE_MACHINE_AMD64

// rectArgs returns the syscall words for a RECT passed by value to a COM method.
// Win64 (x64) ABI: aggregates larger than 8 bytes are passed by reference, so the
// callee receives a pointer to a caller-owned copy. The copy lives in a global so
// the address stays valid however the goroutine stack moves before the call
// (put_Bounds is only ever called on the UI thread).
var rectArg RECT

func rectArgs(r *RECT) []uintptr {
	rectArg = *r
	return []uintptr{uintptr(unsafe.Pointer(&rectArg))}
}
