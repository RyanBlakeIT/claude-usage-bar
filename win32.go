//go:build windows

package main

import (
	"syscall"
	"unsafe"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	dwmapi   = syscall.NewLazyDLL("dwmapi.dll")
	crypt32  = syscall.NewLazyDLL("crypt32.dll")
	advapi32 = syscall.NewLazyDLL("advapi32.dll")
	winhttp  = syscall.NewLazyDLL("winhttp.dll")

	pRegisterClassExW              = user32.NewProc("RegisterClassExW")
	pCreateWindowExW               = user32.NewProc("CreateWindowExW")
	pDefWindowProcW                = user32.NewProc("DefWindowProcW")
	pDestroyWindow                 = user32.NewProc("DestroyWindow")
	pShowWindow                    = user32.NewProc("ShowWindow")
	pGetMessageW                   = user32.NewProc("GetMessageW")
	pTranslateMessage              = user32.NewProc("TranslateMessage")
	pDispatchMessageW              = user32.NewProc("DispatchMessageW")
	pIsDialogMessageW              = user32.NewProc("IsDialogMessageW")
	pPostMessageW                  = user32.NewProc("PostMessageW")
	pSendMessageW                  = user32.NewProc("SendMessageW")
	pPostQuitMessage               = user32.NewProc("PostQuitMessage")
	pSetTimer                      = user32.NewProc("SetTimer")
	pKillTimer                     = user32.NewProc("KillTimer")
	pBeginPaint                    = user32.NewProc("BeginPaint")
	pEndPaint                      = user32.NewProc("EndPaint")
	pInvalidateRect                = user32.NewProc("InvalidateRect")
	pGetClientRect                 = user32.NewProc("GetClientRect")
	pGetWindowRect                 = user32.NewProc("GetWindowRect")
	pSetWindowPos                  = user32.NewProc("SetWindowPos")
	pGetWindow                     = user32.NewProc("GetWindow")
	pIsWindow                      = user32.NewProc("IsWindow")
	pIsWindowVisible               = user32.NewProc("IsWindowVisible")
	pIsIconic                      = user32.NewProc("IsIconic")
	pEnumWindows                   = user32.NewProc("EnumWindows")
	pGetClassNameW                 = user32.NewProc("GetClassNameW")
	pGetWindowTextLengthW          = user32.NewProc("GetWindowTextLengthW")
	pGetWindowTextW                = user32.NewProc("GetWindowTextW")
	pGetWindowThreadProcessId      = user32.NewProc("GetWindowThreadProcessId")
	pGetForegroundWindow           = user32.NewProc("GetForegroundWindow")
	pSetForegroundWindow           = user32.NewProc("SetForegroundWindow")
	pSetWinEventHook               = user32.NewProc("SetWinEventHook")
	pUnhookWinEvent                = user32.NewProc("UnhookWinEvent")
	pSetLayeredWindowAttributes    = user32.NewProc("SetLayeredWindowAttributes")
	pGetDpiForWindow               = user32.NewProc("GetDpiForWindow")
	pGetDpiForSystem               = user32.NewProc("GetDpiForSystem")
	pSetProcessDpiAwarenessContext = user32.NewProc("SetProcessDpiAwarenessContext")
	pSetProcessDPIAware            = user32.NewProc("SetProcessDPIAware")
	pCreatePopupMenu               = user32.NewProc("CreatePopupMenu")
	pAppendMenuW                   = user32.NewProc("AppendMenuW")
	pTrackPopupMenu                = user32.NewProc("TrackPopupMenu")
	pDestroyMenu                   = user32.NewProc("DestroyMenu")
	pGetCursorPos                  = user32.NewProc("GetCursorPos")
	pSetCapture                    = user32.NewProc("SetCapture")
	pReleaseCapture                = user32.NewProc("ReleaseCapture")
	pTrackMouseEvent               = user32.NewProc("TrackMouseEvent")
	pLoadCursorW                   = user32.NewProc("LoadCursorW")
	pMessageBoxW                   = user32.NewProc("MessageBoxW")
	pRegisterWindowMessageW        = user32.NewProc("RegisterWindowMessageW")
	pFillRect                      = user32.NewProc("FillRect")
	pGetDC                         = user32.NewProc("GetDC")
	pReleaseDC                     = user32.NewProc("ReleaseDC")
	pGetSystemMetrics              = user32.NewProc("GetSystemMetrics")
	pCreateIconIndirect            = user32.NewProc("CreateIconIndirect")
	pDestroyIcon                   = user32.NewProc("DestroyIcon")
	pSetFocus                      = user32.NewProc("SetFocus")

	pCreateCompatibleDC     = gdi32.NewProc("CreateCompatibleDC")
	pCreateCompatibleBitmap = gdi32.NewProc("CreateCompatibleBitmap")
	pCreateBitmap           = gdi32.NewProc("CreateBitmap")
	pSelectObject           = gdi32.NewProc("SelectObject")
	pDeleteObject           = gdi32.NewProc("DeleteObject")
	pDeleteDC               = gdi32.NewProc("DeleteDC")
	pCreateSolidBrush       = gdi32.NewProc("CreateSolidBrush")
	pCreateRoundRectRgn     = gdi32.NewProc("CreateRoundRectRgn")
	pFillRgn                = gdi32.NewProc("FillRgn")
	pSetBkMode              = gdi32.NewProc("SetBkMode")
	pSetTextColor           = gdi32.NewProc("SetTextColor")
	pTextOutW               = gdi32.NewProc("TextOutW")
	pGetTextExtentPoint32W  = gdi32.NewProc("GetTextExtentPoint32W")
	pCreateFontW            = gdi32.NewProc("CreateFontW")
	pBitBlt                 = gdi32.NewProc("BitBlt")
	pGetPixel               = gdi32.NewProc("GetPixel")
	pEllipse                = gdi32.NewProc("Ellipse")
	pGetStockObject         = gdi32.NewProc("GetStockObject")

	pGetModuleHandleW           = kernel32.NewProc("GetModuleHandleW")
	pCreateMutexW               = kernel32.NewProc("CreateMutexW")
	pOpenProcess                = kernel32.NewProc("OpenProcess")
	pQueryFullProcessImageNameW = kernel32.NewProc("QueryFullProcessImageNameW")
	pCloseHandle                = kernel32.NewProc("CloseHandle")
	pLocalFree                  = kernel32.NewProc("LocalFree")

	pLoadLibraryExW = kernel32.NewProc("LoadLibraryExW")
	pGetProcAddress = kernel32.NewProc("GetProcAddress")

	pShellNotifyIconW = shell32.NewProc("Shell_NotifyIconW")
	pShellExecuteW    = shell32.NewProc("ShellExecuteW")

	pDwmGetWindowAttribute = dwmapi.NewProc("DwmGetWindowAttribute")

	pCryptProtectData   = crypt32.NewProc("CryptProtectData")
	pCryptUnprotectData = crypt32.NewProc("CryptUnprotectData")

	pRegOpenKeyExW    = advapi32.NewProc("RegOpenKeyExW")
	pRegSetValueExW   = advapi32.NewProc("RegSetValueExW")
	pRegQueryValueExW = advapi32.NewProc("RegQueryValueExW")
	pRegDeleteValueW  = advapi32.NewProc("RegDeleteValueW")
	pRegCloseKey      = advapi32.NewProc("RegCloseKey")

	pWinHttpOpen            = winhttp.NewProc("WinHttpOpen")
	pWinHttpConnect         = winhttp.NewProc("WinHttpConnect")
	pWinHttpOpenRequest     = winhttp.NewProc("WinHttpOpenRequest")
	pWinHttpSendRequest     = winhttp.NewProc("WinHttpSendRequest")
	pWinHttpReceiveResponse = winhttp.NewProc("WinHttpReceiveResponse")
	pWinHttpQueryHeaders    = winhttp.NewProc("WinHttpQueryHeaders")
	pWinHttpReadData        = winhttp.NewProc("WinHttpReadData")
	pWinHttpCloseHandle     = winhttp.NewProc("WinHttpCloseHandle")
	pWinHttpSetTimeouts     = winhttp.NewProc("WinHttpSetTimeouts")
)

const (
	WS_POPUP         = 0x80000000
	WS_CHILD         = 0x40000000
	WS_VISIBLE       = 0x10000000
	WS_CAPTION       = 0x00C00000
	WS_SYSMENU       = 0x00080000
	WS_TABSTOP       = 0x00010000
	WS_EX_LAYERED    = 0x00080000
	WS_EX_TOOLWINDOW = 0x00000080
	WS_EX_NOACTIVATE = 0x08000000
	WS_EX_TOPMOST    = 0x00000008
	WS_EX_CLIENTEDGE = 0x00000200
	WS_EX_DLGMODAL   = 0x00000001

	WM_DESTROY       = 0x0002
	WM_CLOSE         = 0x0010
	WM_PAINT         = 0x000F
	WM_ERASEBKGND    = 0x0014
	WM_SETFONT       = 0x0030
	WM_MOUSEACTIVATE = 0x0021
	WM_COMMAND       = 0x0111
	WM_TIMER         = 0x0113
	WM_MOUSEMOVE     = 0x0200
	WM_LBUTTONDOWN   = 0x0201
	WM_LBUTTONUP     = 0x0202
	WM_LBUTTONDBLCLK = 0x0203
	WM_RBUTTONUP     = 0x0205
	WM_CAPTURECHANGE = 0x0215
	WM_MOUSELEAVE    = 0x02A3
	WM_APP           = 0x8000

	NIM_ADD     = 0
	NIM_MODIFY  = 1
	NIM_DELETE  = 2
	NIF_MESSAGE = 1
	NIF_ICON    = 2
	NIF_TIP     = 4

	MF_STRING    = 0x0
	MF_GRAYED    = 0x1
	MF_CHECKED   = 0x8
	MF_POPUP     = 0x10
	MF_SEPARATOR = 0x800

	TPM_RIGHTBUTTON = 0x2
	TPM_NONOTIFY    = 0x80
	TPM_RETURNCMD   = 0x100

	SWP_NOSIZE       = 0x1
	SWP_NOMOVE       = 0x2
	SWP_NOZORDER     = 0x4
	SWP_NOACTIVATE   = 0x10
	SWP_SHOWWINDOW   = 0x40
	SWP_HIDEWINDOW   = 0x80
	SWP_NOOWNERORDER = 0x200

	SW_HIDE = 0

	GW_HWNDPREV = 3
	GW_OWNER    = 4

	TME_LEAVE     = 2
	MA_NOACTIVATE = 3
	LWA_COLORKEY  = 1
	SRCCOPY       = 0x00CC0020
	TRANSPARENT   = 1

	WHITE_BRUSH = 0
	BLACK_BRUSH = 4
	NULL_PEN    = 8

	DWMWA_EXTENDED_FRAME_BOUNDS = 9
	DWMWA_CLOAKED               = 14

	SM_CXSCREEN = 0
	SM_CYSCREEN = 1
	SM_CXSMICON = 49

	PROCESS_QUERY_LIMITED_INFORMATION = 0x1000
	ERROR_ALREADY_EXISTS              = 183

	EVENT_SYSTEM_FOREGROUND     = 0x0003
	EVENT_SYSTEM_MINIMIZESTART  = 0x0016
	EVENT_SYSTEM_MINIMIZEEND    = 0x0017
	EVENT_OBJECT_DESTROY        = 0x8001
	EVENT_OBJECT_SHOW           = 0x8002
	EVENT_OBJECT_HIDE           = 0x8003
	EVENT_OBJECT_LOCATIONCHANGE = 0x800B
	WINEVENT_SKIPOWNPROCESS     = 0x2

	MB_OK              = 0x0
	MB_YESNO           = 0x4
	MB_ICONERROR       = 0x10
	MB_ICONQUESTION    = 0x20
	MB_ICONINFORMATION = 0x40
	IDYES              = 6
	IDOK               = 1
	IDCANCEL           = 2

	BS_DEFPUSHBUTTON = 0x1
	ES_AUTOHSCROLL   = 0x80
)

type POINT struct{ X, Y int32 }
type RECT struct{ Left, Top, Right, Bottom int32 }

type WNDCLASSEXW struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       uintptr
}

type MSG struct {
	Hwnd     uintptr
	Message  uint32
	WParam   uintptr
	LParam   uintptr
	Time     uint32
	Pt       POINT
	LPrivate uint32
}

type PAINTSTRUCT struct {
	Hdc         uintptr
	FErase      int32
	RcPaint     RECT
	FRestore    int32
	FIncUpdate  int32
	RgbReserved [32]byte
}

type NOTIFYICONDATAW struct {
	CbSize           uint32
	HWnd             uintptr
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            uintptr
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UVersion         uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
	GuidItem         [16]byte
	HBalloonIcon     uintptr
}

type TRACKMOUSEEVENT struct {
	CbSize      uint32
	DwFlags     uint32
	HwndTrack   uintptr
	DwHoverTime uint32
}

type ICONINFO struct {
	FIcon    int32
	XHotspot uint32
	YHotspot uint32
	HbmMask  uintptr
	HbmColor uintptr
}

type SIZE struct{ CX, CY int32 }

type DATA_BLOB struct {
	CbData uint32
	PbData *byte
}

func u16(s string) *uint16 {
	p, err := syscall.UTF16PtrFromString(s)
	if err != nil {
		p, _ = syscall.UTF16PtrFromString("")
	}
	return p
}

func up(p *uint16) uintptr { return uintptr(unsafe.Pointer(p)) }

func rgb(r, g, b uint8) uint32 { return uint32(r) | uint32(g)<<8 | uint32(b)<<16 }

func loword(v uintptr) uint16 { return uint16(v & 0xFFFF) }

func signedLoHi(v uintptr) (int32, int32) {
	return int32(int16(v & 0xFFFF)), int32(int16((v >> 16) & 0xFFFF))
}

func messageBox(hwnd uintptr, text, caption string, flags uintptr) int {
	r, _, _ := pMessageBoxW.Call(hwnd, up(u16(text)), up(u16(caption)), flags)
	return int(r)
}

func openURL(url string) {
	pShellExecuteW.Call(0, up(u16("open")), up(u16(url)), 0, 0, 1)
}

func windowText(hwnd uintptr) string {
	n, _, _ := pGetWindowTextLengthW.Call(hwnd)
	if n == 0 {
		return ""
	}
	buf := make([]uint16, n+1)
	pGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), n+1)
	return syscall.UTF16ToString(buf)
}

func className(hwnd uintptr) string {
	buf := make([]uint16, 128)
	pGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), 128)
	return syscall.UTF16ToString(buf)
}

func dpiForWindow(hwnd uintptr) uint32 {
	if hwnd != 0 && pGetDpiForWindow.Find() == nil {
		if r, _, _ := pGetDpiForWindow.Call(hwnd); r != 0 {
			return uint32(r)
		}
	}
	if pGetDpiForSystem.Find() == nil {
		if r, _, _ := pGetDpiForSystem.Call(); r != 0 {
			return uint32(r)
		}
	}
	return 96
}

func makeFont(px int32, weight int32, quality uintptr) uintptr {
	f, _, _ := pCreateFontW.Call(uintptr(uint32(-px)), 0, 0, 0, uintptr(weight),
		0, 0, 0, 1 /*DEFAULT_CHARSET*/, 0, 0, quality, 0, up(u16("Segoe UI")))
	return f
}

func textExtent(hdc uintptr, s string) SIZE {
	var sz SIZE
	if s == "" {
		return sz
	}
	w, _ := syscall.UTF16FromString(s)
	pGetTextExtentPoint32W.Call(hdc, uintptr(unsafe.Pointer(&w[0])), uintptr(len(w)-1), uintptr(unsafe.Pointer(&sz)))
	return sz
}

func textOut(hdc uintptr, x, y int32, s string) {
	if s == "" {
		return
	}
	w, _ := syscall.UTF16FromString(s)
	pTextOutW.Call(hdc, uintptr(x), uintptr(y), uintptr(unsafe.Pointer(&w[0])), uintptr(len(w)-1))
}
