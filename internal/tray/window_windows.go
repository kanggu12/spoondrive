package tray

import (
	"bytes"
	"embed"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"path"
	"strconv"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// pictures has the icon in every size that Windows asks for: the four marks beside each other, above for a dark taskbar and below for a light one.
//
//go:embed icons/*.png
var pictures embed.FS

// sizes are those of the pictures.
var sizes = []int{16, 20, 24, 28, 32, 40, 48}

var (
	user  = windows.NewLazySystemDLL("user32.dll")
	gdi   = windows.NewLazySystemDLL("gdi32.dll")
	shell = windows.NewLazySystemDLL("shell32.dll")
	dwm   = windows.NewLazySystemDLL("dwmapi.dll")

	registerClass   = user.NewProc("RegisterClassExW")
	createWindow    = user.NewProc("CreateWindowExW")
	defaultAnswer   = user.NewProc("DefWindowProcW")
	destroyWindow   = user.NewProc("DestroyWindow")
	showWindow      = user.NewProc("ShowWindow")
	setForeground   = user.NewProc("SetForegroundWindow")
	setFocus        = user.NewProc("SetFocus")
	getFocus        = user.NewProc("GetFocus")
	placeWindow     = user.NewProc("SetWindowPos")
	setText         = user.NewProc("SetWindowTextW")
	getMessage      = user.NewProc("GetMessageW")
	isForDialog     = user.NewProc("IsDialogMessageW")
	translate       = user.NewProc("TranslateMessage")
	dispatch        = user.NewProc("DispatchMessageW")
	post            = user.NewProc("PostMessageW")
	send            = user.NewProc("SendMessageW")
	quit            = user.NewProc("PostQuitMessage")
	findWindow      = user.NewProc("FindWindowW")
	registerMessage = user.NewProc("RegisterWindowMessageW")
	setTimer        = user.NewProc("SetTimer")
	invalidate      = user.NewProc("InvalidateRect")
	beginPaint      = user.NewProc("BeginPaint")
	endPaint        = user.NewProc("EndPaint")
	drawText        = user.NewProc("DrawTextW")
	fillRect        = user.NewProc("FillRect")
	getClient       = user.NewProc("GetClientRect")
	systemColour    = user.NewProc("GetSysColor")
	parameters      = user.NewProc("SystemParametersInfoW")
	metricFor       = user.NewProc("GetSystemMetricsForDpi")
	dpiOfWindow     = user.NewProc("GetDpiForWindow")
	beAware         = user.NewProc("SetProcessDpiAwarenessContext")
	monitorAt       = user.NewProc("MonitorFromRect")
	monitorInfo     = user.NewProc("GetMonitorInfoW")
	createIcon      = user.NewProc("CreateIconIndirect")
	destroyIcon     = user.NewProc("DestroyIcon")
	drawIcon        = user.NewProc("DrawIconEx")
	loadCursor      = user.NewProc("LoadCursorW")
	getCursor       = user.NewProc("GetCursorPos")
	letForeground   = user.NewProc("AllowSetForegroundWindow")

	createDC       = gdi.NewProc("CreateCompatibleDC")
	createBitmap   = gdi.NewProc("CreateCompatibleBitmap")
	createPicture  = gdi.NewProc("CreateDIBSection")
	createMask     = gdi.NewProc("CreateBitmap")
	selectObject   = gdi.NewProc("SelectObject")
	dropObject     = gdi.NewProc("DeleteObject")
	deleteDC       = gdi.NewProc("DeleteDC")
	copyBits       = gdi.NewProc("BitBlt")
	createBrush    = gdi.NewProc("CreateSolidBrush")
	createFont     = gdi.NewProc("CreateFontW")
	setTextColour  = gdi.NewProc("SetTextColor")
	setBackground  = gdi.NewProc("SetBkMode")
	notify         = shell.NewProc("Shell_NotifyIconW")
	whereIcon      = shell.NewProc("Shell_NotifyIconGetRect")
	windowProperty = dwm.NewProc("DwmSetWindowAttribute")
)

// What Windows calls them.
const (
	wmDestroy     = 0x0002
	wmActivate    = 0x0006
	wmPaint       = 0x000F
	wmClose       = 0x0010
	wmErase       = 0x0014
	wmSettings    = 0x001A
	wmDrawItem    = 0x002B
	wmContextMenu = 0x007B
	wmCommand     = 0x0111
	wmTimer       = 0x0113
	wmDisplay     = 0x007E
	wmDpi         = 0x02E0
	wmUser        = 0x0400
	wmApp         = 0x8000
)

type rect struct{ left, top, right, bottom int32 }

type point struct{ x, y int32 }

type message struct {
	window  windows.HWND
	what    uint32
	w       uintptr
	l       uintptr
	time    uint32
	at      point
	private uint32
}

type class struct {
	size, style                        uint32
	answer                             uintptr
	extraClass, extraWindow            int32
	instance, icon, cursor, background windows.Handle
	menu, name                         *uint16
	small                              windows.Handle
}

// item is NOTIFYICONDATAW.
type item struct {
	size     uint32
	window   windows.HWND
	id       uint32
	flags    uint32
	message  uint32
	icon     windows.Handle
	tip      [128]uint16
	state    uint32
	mask     uint32
	info     [256]uint16
	version  uint32
	title    [64]uint16
	infoKind uint32
	guid     windows.GUID
	balloon  windows.Handle
}

// drawn is DRAWITEMSTRUCT: a button that has to be drawn.
type drawn struct {
	_, id, _, _, state uint32
	_                  windows.HWND
	dc                 windows.Handle
	at                 rect
	_                  uintptr
}

type painting struct {
	dc       windows.Handle
	erase    int32
	at       rect
	restore  int32
	update   int32
	reserved [32]byte
}

type monitor struct {
	size      uint32
	all, work rect
	flags     uint32
}

type bitmapHeader struct {
	size          uint32
	width, height int32
	planes, bits  uint16
	compression   uint32
	imageSize     uint32
	xPerM, yPerM  int32
	used, needed  uint32
}

type iconInfo struct {
	isIcon       int32
	x, y         uint32
	mask, colour windows.Handle
}

// colour is a colour as GDI has it: blue, green and red from the top down.
type colour uint32

func rgb(hex uint32) colour { return colour(hex>>16&0xff | hex&0xff00 | hex&0xff<<16) }

// look is the set of colours of the window.
type look struct {
	back, text, dim, line, key, pressed, accent, bad, on colour
}

var (
	dark  = look{rgb(0x17181B), rgb(0xF1ECE3), rgb(0xA3A4AA), rgb(0x303238), rgb(0x282A2F), rgb(0x383B42), rgb(0xE88E6C), rgb(0xFF8A80), rgb(0x17181B)}
	light = look{rgb(0xFBFAF8), rgb(0x1B1C1F), rgb(0x5E6068), rgb(0xDCDAD5), rgb(0xEDEBE6), rgb(0xDEDBD4), rgb(0xB4532F), rgb(0xB3261E), rgb(0xFFFFFF)}
)

// looks returns the colours that the person has chosen for programs, and whether the taskbar is a light one.
func looks() (l look, bar bool) {
	l = dark
	if k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, registry.QUERY_VALUE); err == nil {
		defer k.Close()
		if v, _, err := k.GetIntegerValue("AppsUseLightTheme"); err != nil || v != 0 {
			l = light
		}
		v, _, err := k.GetIntegerValue("SystemUsesLightTheme")
		bar = err == nil && v != 0
	}
	// Somebody who needs strong contrasts has chosen all colours.
	contrast := struct {
		size, flags uint32
		name        *uint16
	}{size: 16}
	const getContrast, isOn = 0x42, 1
	if ok, _, _ := parameters.Call(getContrast, uintptr(contrast.size), uintptr(unsafe.Pointer(&contrast)), 0); ok != 0 && contrast.flags&isOn != 0 {
		of := func(n uintptr) colour { c, _, _ := systemColour.Call(n); return colour(c) }
		const window, text, grey, face, faceText, chosen, chosenText = 5, 8, 17, 15, 18, 13, 14
		l = look{back: of(window), text: of(text), dim: of(text), line: of(text), key: of(face), pressed: of(face), accent: of(chosen), bad: of(text), on: of(chosenText)}
	}
	return l, bar
}

// picture makes an icon of Windows from one of the pictures, for a size in pixels.
func picture(mark Mark, lightBar bool, want int) (windows.Handle, error) {
	// The next larger one is made smaller by Windows, which looks better than the other way around.
	n := sizes[len(sizes)-1]
	for _, s := range sizes {
		if s >= want {
			n = s
			break
		}
	}
	data, err := pictures.ReadFile(path.Join("icons", strconv.Itoa(n)+".png"))
	if err != nil {
		return 0, err
	}
	all, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return 0, err
	}
	from := image.Pt(int(mark)*n, 0)
	if lightBar {
		from.Y = n
	}
	// This has the colours multiplied with the cover, and GDI wants the same with blue first.
	one := image.NewRGBA(image.Rect(0, 0, n, n))
	draw.Draw(one, one.Bounds(), all, from, draw.Src)
	head := bitmapHeader{size: uint32(unsafe.Sizeof(bitmapHeader{})), width: int32(n), height: int32(-n), planes: 1, bits: 32}
	var bits *byte
	bitmap, _, err := createPicture.Call(0, uintptr(unsafe.Pointer(&head)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bitmap == 0 {
		return 0, fmt.Errorf("no room for a picture: %w", err)
	}
	defer dropObject.Call(bitmap)
	to := unsafe.Slice(bits, n*n*4)
	for i := 0; i < len(to); i += 4 {
		// An icon has its colours as they are, and not multiplied.
		r, g, b, a := int(one.Pix[i]), int(one.Pix[i+1]), int(one.Pix[i+2]), int(one.Pix[i+3])
		if a > 0 {
			r, g, b = min(255, r*255/a), min(255, g*255/a), min(255, b*255/a)
		}
		to[i], to[i+1], to[i+2], to[i+3] = byte(b), byte(g), byte(r), byte(a)
	}
	mask, _, err := createMask.Call(uintptr(n), uintptr(n), 1, 1, 0)
	if mask == 0 {
		return 0, fmt.Errorf("no room for a picture: %w", err)
	}
	defer dropObject.Call(mask)
	icon, _, err := createIcon.Call(uintptr(unsafe.Pointer(&iconInfo{isIcon: 1, mask: windows.Handle(mask), colour: windows.Handle(bitmap)})))
	if icon == 0 {
		return 0, fmt.Errorf("no icon: %w", err)
	}
	return windows.Handle(icon), nil
}

// text is a text as Windows takes it.
func text(s string) *uint16 {
	p, err := windows.UTF16PtrFromString(s)
	if err != nil {
		// Only a zero in it does that.
		p, _ = windows.UTF16PtrFromString("?")
	}
	return p
}
