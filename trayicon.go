//go:build windows

// Tray icon rendering. The icon is a 32-bit image with real alpha: a rounded
// square in the usage color filling the whole icon cell, with the number drawn
// as large as fits and in whichever of near-black or white contrasts more with
// the fill. Digits are positioned by their measured ink, not the font's cell
// box, so they are truly centered at 16px.
package main

import (
	"math"
	"syscall"
	"unsafe"
)

var (
	pCreateDIBSection = gdi32.NewProc("CreateDIBSection")
	pGetTextFaceW     = gdi32.NewProc("GetTextFaceW")
)

type bitmapInfoHeader struct {
	Size          uint32
	Width         int32
	Height        int32
	Planes        uint16
	BitCount      uint16
	Compression   uint32
	SizeImage     uint32
	XPelsPerMeter int32
	YPelsPerMeter int32
	ClrUsed       uint32
	ClrImportant  uint32
}

// dib is a top-down 32bpp DIB section selected into its own memory DC.
type dib struct {
	dc, bmp, old uintptr
	px           []uint32 // 0xAARRGGBB
	w, h         int
}

func newDIB(screen uintptr, w, h int) *dib {
	bi := bitmapInfoHeader{Size: 40, Width: int32(w), Height: -int32(h), Planes: 1, BitCount: 32}
	var bits uintptr
	bmp, _, _ := pCreateDIBSection.Call(screen, uintptr(unsafe.Pointer(&bi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bmp == 0 || bits == 0 {
		return nil
	}
	dc, _, _ := pCreateCompatibleDC.Call(screen)
	old, _, _ := pSelectObject.Call(dc, bmp)
	return &dib{dc: dc, bmp: bmp, old: old, w: w, h: h,
		px: unsafe.Slice((*uint32)(unsafe.Pointer(bits)), w*h)}
}

// release frees the DC; the bitmap is freed too unless keep is set.
func (d *dib) release(keep bool) {
	pSelectObject.Call(d.dc, d.old)
	pDeleteDC.Call(d.dc)
	if !keep {
		pDeleteObject.Call(d.bmp)
	}
}

func (d *dib) fill(c uint32) {
	for i := range d.px {
		d.px[i] = c
	}
}

// iconFont returns a bold font of the given em size: Bahnschrift (narrow digits,
// on every Windows 10/11 install) if present, else Segoe UI.
func iconFont(dc uintptr, px int32) uintptr {
	f := makeFontFace(px, 700, 4 /*ANTIALIASED*/, "Bahnschrift")
	of, _, _ := pSelectObject.Call(dc, f)
	buf := make([]uint16, 64)
	pGetTextFaceW.Call(dc, uintptr(len(buf)), uintptr(unsafe.Pointer(&buf[0])))
	pSelectObject.Call(dc, of)
	if syscall.UTF16ToString(buf) == "Bahnschrift" {
		return f
	}
	pDeleteObject.Call(f)
	return makeFontFace(px, 700, 4, "Segoe UI")
}

func makeFontFace(px int32, weight int32, quality uintptr, face string) uintptr {
	f, _, _ := pCreateFontW.Call(uintptr(uint32(-px)), 0, 0, 0, uintptr(weight),
		0, 0, 0, 1 /*DEFAULT_CHARSET*/, 0, 0, quality, 0, up(u16(face)))
	return f
}

// inkBox draws s in white on black into scratch and returns the bounding box of
// the lit pixels relative to the draw origin. ok is false if nothing was drawn
// or the text ran off the scratch bitmap (so it can't be trusted to fit).
func inkBox(scratch *dib, font uintptr, s string) (x0, y0, x1, y1 int, ok bool) {
	o := scratch.w / 6 // margin for glyph overhang on the left/top
	scratch.fill(0)
	of, _, _ := pSelectObject.Call(scratch.dc, font)
	pSetBkMode.Call(scratch.dc, TRANSPARENT)
	pSetTextColor.Call(scratch.dc, uintptr(rgb(255, 255, 255)))
	textOut(scratch.dc, int32(o), int32(o), s)
	pSelectObject.Call(scratch.dc, of)
	x0, y0, x1, y1 = scratch.w, scratch.h, -1, -1
	for y := 0; y < scratch.h; y++ {
		for x := 0; x < scratch.w; x++ {
			v := scratch.px[y*scratch.w+x]
			if v>>16&0xFF > 48 || v>>8&0xFF > 48 || v&0xFF > 48 {
				x0, x1 = min(x0, x), max(x1, x)
				y0, y1 = min(y0, y), max(y1, y)
			}
		}
	}
	if x1 < 0 || x0 == 0 || y0 == 0 || x1 >= scratch.w-1 || y1 >= scratch.h-1 {
		return 0, 0, 0, 0, false
	}
	return x0 - o, y0 - o, x1 - o, y1 - o, true
}

// relLum is WCAG relative luminance of a COLORREF.
func relLum(c uint32) float64 {
	ch := func(v uint32) float64 {
		s := float64(v) / 255
		if s <= 0.03928 {
			return s / 12.92
		}
		return math.Pow((s+0.055)/1.055, 2.4)
	}
	return 0.2126*ch(c&0xFF) + 0.7152*ch(c>>8&0xFF) + 0.0722*ch(c>>16&0xFF)
}

// textColorOn picks near-black or white, whichever contrasts more with bg.
func textColorOn(bg uint32) uint32 {
	dark, light := rgb(24, 24, 22), rgb(255, 255, 255)
	lb := relLum(bg)
	cDark := (lb + 0.05) / (relLum(dark) + 0.05)
	cLight := (relLum(light) + 0.05) / (lb + 0.05)
	if cDark >= cLight {
		return dark
	}
	return light
}

// roundedCoverage returns, per pixel, how much of it (0..255) lies inside a
// rounded square of size n with corner radius r (4x4 supersampled).
func roundedCoverage(n int, r float64) []uint8 {
	cov := make([]uint8, n*n)
	const ss = 4
	fn := float64(n)
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			hit := 0
			for sy := 0; sy < ss; sy++ {
				for sx := 0; sx < ss; sx++ {
					px := float64(x) + (float64(sx)+0.5)/ss
					py := float64(y) + (float64(sy)+0.5)/ss
					// distance outside the inner (r-inset) square, per axis
					dx := math.Max(0, math.Max(r-px, px-(fn-r)))
					dy := math.Max(0, math.Max(r-py, py-(fn-r)))
					if dx*dx+dy*dy <= r*r {
						hit++
					}
				}
			}
			cov[y*n+x] = uint8(hit * 255 / (ss * ss))
		}
	}
	return cov
}

// renderTrayIcon builds an HICON of size n showing label on a bg-colored tile.
func renderTrayIcon(n int, label string, bg uint32) uintptr {
	screen, _, _ := pGetDC.Call(0)
	defer pReleaseDC.Call(0, screen)

	img := newDIB(screen, n, n)
	if img == nil {
		return 0
	}
	scratch := newDIB(screen, n*3, n*3)
	if scratch == nil {
		img.release(false)
		return 0
	}
	defer scratch.release(false)

	// Opaque fill first so antialiased text blends against the tile color.
	bgARGB := 0xFF000000 | (bg&0xFF)<<16 | (bg & 0xFF00) | (bg>>16)&0xFF
	img.fill(bgARGB)

	// Largest font whose ink fits the tile with a small margin.
	pad := int(math.Max(1, math.Round(float64(n)/16)))
	maxW, maxH := n-2*pad, int(math.Round(float64(n)*0.78))
	var font uintptr
	var ix0, iy0, ix1, iy1 int
	for em := int32(n + n/3); em >= 5; em-- {
		f := iconFont(scratch.dc, em)
		x0, y0, x1, y1, ok := inkBox(scratch, f, label)
		if ok && x1-x0+1 <= maxW && y1-y0+1 <= maxH {
			font, ix0, iy0, ix1, iy1 = f, x0, y0, x1, y1
			break
		}
		pDeleteObject.Call(f)
	}
	if font != 0 {
		inkW, inkH := ix1-ix0+1, iy1-iy0+1
		ox := (n-inkW)/2 - ix0
		oy := (n-inkH)/2 - iy0
		of, _, _ := pSelectObject.Call(img.dc, font)
		pSetBkMode.Call(img.dc, TRANSPARENT)
		pSetTextColor.Call(img.dc, uintptr(textColorOn(bg)))
		textOut(img.dc, int32(ox), int32(oy), label)
		pSelectObject.Call(img.dc, of)
		pDeleteObject.Call(font)
	}

	// GDI text clears the alpha byte; set alpha from the tile shape everywhere.
	cov := roundedCoverage(n, float64(n)*0.22)
	for i, c := range img.px {
		img.px[i] = c&0x00FFFFFF | uint32(cov[i])<<24
	}

	img.release(true)
	defer pDeleteObject.Call(img.bmp)
	mask, _, _ := pCreateBitmap.Call(uintptr(n), uintptr(n), 1, 1, 0)
	if mask != 0 { // all-black mask: the color bitmap's alpha decides
		mdc, _, _ := pCreateCompatibleDC.Call(screen)
		om, _, _ := pSelectObject.Call(mdc, mask)
		rc := RECT{0, 0, int32(n), int32(n)}
		black, _, _ := pGetStockObject.Call(BLACK_BRUSH)
		pFillRect.Call(mdc, uintptr(unsafe.Pointer(&rc)), black)
		pSelectObject.Call(mdc, om)
		pDeleteDC.Call(mdc)
		defer pDeleteObject.Call(mask)
	}
	ii := ICONINFO{FIcon: 1, HbmMask: mask, HbmColor: img.bmp}
	icon, _, _ := pCreateIconIndirect.Call(uintptr(unsafe.Pointer(&ii)))
	return icon
}
