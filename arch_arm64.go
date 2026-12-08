//go:build windows && arm64

package main

// Folder name of the per-architecture binaries inside a WebView2 runtime install
// (...\EdgeWebView\Application\<ver>\EBWebView\<archDir>).
const archDir = "arm64"

// PE machine type a WebView2Loader.dll must have to load into this process.
const peMachine = 0xAA64 // IMAGE_FILE_MACHINE_ARM64

// rectArgs returns the syscall words for a RECT passed by value to a COM method.
// Windows ARM64 follows AAPCS64: a non-floating composite of 16 bytes or less is
// passed in two consecutive general registers, not by reference. RECT is four
// int32s, so it travels as {Left|Top<<32, Right|Bottom<<32} in x1/x2.
func rectArgs(r *RECT) []uintptr {
	return []uintptr{
		uintptr(uint32(r.Left)) | uintptr(uint32(r.Top))<<32,
		uintptr(uint32(r.Right)) | uintptr(uint32(r.Bottom))<<32,
	}
}
