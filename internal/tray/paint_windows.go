package tray

import (
	"slices"
	"strconv"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The fonts.
const (
	plainFont = iota
	titleFont
	smallFont
	keyFont
)

// What is where in the window, in pixels at the usual scale.
const (
	width   = 340
	edge    = 16
	headTop = 14
	rowHigh = 26
	keyHigh = 32
	gap     = 8
)

// How a text is drawn.
const (
	wraps    = 0x10
	oneLine  = 0x20
	middle   = 0x4
	right    = 0x2
	centre   = 0x1
	dots     = 0x8000
	noPrefix = 0x800
	measures = 0x400
)

// page goes through all that is in the window from the top to the bottom, and returns how high that is. Without a place to draw on it only measures, so that
// what is measured and what is drawn are always the same.
func (t *tray) page(dc uintptr, draws bool) int32 {
	l, wide := t.look, t.px(width)
	in := rect{t.px(edge), 0, wide - t.px(edge), 0}
	write := func(s string, font int, c colour, at rect, how uintptr) int32 {
		_, _, _ = selectObject.Call(dc, uintptr(t.fonts[font]))
		_, _, _ = setTextColour.Call(dc, uintptr(c))
		p, err := windows.UTF16FromString(s)
		if err != nil || len(p) < 2 {
			return 0
		}
		if !draws {
			how |= measures
		}
		high, _, _ := drawText.Call(dc, uintptr(unsafe.Pointer(&p[0])), uintptr(len(p)-1), uintptr(unsafe.Pointer(&at)), how|noPrefix)
		return int32(high)
	}
	box := func(at rect, c colour) {
		if !draws {
			return
		}
		b, _, _ := createBrush.Call(uintptr(c))
		_, _, _ = fillRect.Call(dc, uintptr(unsafe.Pointer(&at)), b)
		_, _, _ = dropObject.Call(b)
	}
	const transparent = 1
	_, _, _ = setBackground.Call(dc, transparent)

	// The name with the version beside it.
	y := t.px(headTop)
	head := rect{in.left, y, in.right, y + t.px(22)}
	if draws && t.logo != 0 {
		_, _, _ = drawIcon.Call(dc, uintptr(in.left), uintptr(y), uintptr(t.logo), uintptr(t.px(20)), uintptr(t.px(20)), 0, 0, 3)
	}
	head.left += t.px(28)
	name := head
	p, _ := windows.UTF16FromString("spoondrive")
	_, _, _ = selectObject.Call(dc, uintptr(t.fonts[keyFont]))
	_, _, _ = drawText.Call(dc, uintptr(unsafe.Pointer(&p[0])), uintptr(len(p)-1), uintptr(unsafe.Pointer(&name)), oneLine|measures)
	write("spoondrive", keyFont, l.text, head, oneLine|middle)
	head.left = name.right + t.px(gap)
	write(t.Version, smallFont, l.dim, head, oneLine|middle)
	y = head.bottom + t.px(12)
	box(rect{0, y, wide, y + 1}, l.line)
	y += t.px(14)

	// How things stand. A bar in front of it says at a glance that somebody is needed.
	title := l.text
	if t.shown.Mark == Needed {
		title = l.bad
	}
	y += write(t.shown.Title, titleFont, title, rect{in.left, y, in.right, y + t.px(60)}, wraps) + t.px(3)
	y += write(t.shown.Detail, plainFont, l.dim, rect{in.left, y, in.right, y + t.px(120)}, wraps|dots)
	y += t.px(12)

	// The files. The state has its own column, so that all names end at the same place.
	if len(t.shown.Rows) > 0 {
		box(rect{in.left, y, in.right, y + 1}, l.line)
		y += t.px(4)
		for _, r := range t.shown.Rows {
			state := l.dim
			if r.Bad {
				state = l.bad
			}
			column := t.px(118)
			write(r.Name, plainFont, l.text, rect{in.left, y, in.right - column - t.px(gap), y + t.px(rowHigh)}, oneLine|middle|dots)
			write(r.State, smallFont, state, rect{in.right - column, y, in.right, y + t.px(rowHigh)}, oneLine|middle|right)
			if r.Part > 0 {
				low := y + t.px(rowHigh) - t.px(2)
				box(rect{in.left, low, in.right, low + t.px(2)}, l.line)
				box(rect{in.left, low, in.left + int32(float64(in.right-in.left)*r.Part), low + t.px(2)}, l.accent)
			}
			y += t.px(rowHigh)
		}
		if t.shown.More > 0 {
			write("and "+strconv.Itoa(t.shown.More)+" more", smallFont, l.dim, rect{in.left, y, in.right, y + t.px(rowHigh)}, oneLine|middle)
			y += t.px(rowHigh)
		}
		y += t.px(10)
	}
	return y
}

// arrange gives the window its size and its place beside the icon, and the buttons theirs.
func (t *tray) arrange() {
	screen, _, _ := createDC.Call(0)
	y := t.page(screen, false)
	_, _, _ = deleteDC.Call(screen)

	// All buttons that are there share the width. The one that helps is first. While somebody looks at them, one that goes leaves its place empty:
	// otherwise the others move, and a press that was for it turns the drive off.
	there := map[int]bool{actButton: t.shown.Do != nil, openButton: !t.shown.Down, downButton: true}
	var ids []int
	const hidden, shown = 0, 4
	for _, id := range []int{actButton, openButton, downButton} {
		if there[id] || t.open.Load() && slices.Contains(t.places, id) {
			ids = append(ids, id)
		}
		how := uintptr(hidden)
		if there[id] {
			how = shown
		}
		_, _, _ = showWindow.Call(uintptr(t.keys[id]), how)
	}
	t.places = ids
	if t.shown.Do != nil {
		_, _, _ = setText.Call(uintptr(t.keys[actButton]), uintptr(unsafe.Pointer(text(t.shown.Do.Label))))
	}
	room := t.px(width) - 2*t.px(edge) - int32(len(ids)-1)*t.px(gap)
	const noOrder, noActivate = 0x4, 0x10
	for i, id := range ids {
		from := room * int32(i) / int32(len(ids))
		to := room * int32(i+1) / int32(len(ids))
		_, _, _ = placeWindow.Call(uintptr(t.keys[id]), 0, uintptr(t.px(edge)+from+int32(i)*t.px(gap)), uintptr(y), uintptr(to-from), uintptr(t.px(keyHigh)), noOrder|noActivate)
	}
	wide, high := t.px(width), y+t.px(keyHigh)+t.px(edge)

	at := t.beside
	const nearest = 2
	m, _, _ := monitorAt.Call(uintptr(unsafe.Pointer(&at)), nearest)
	info := monitor{}
	info.size = uint32(unsafe.Sizeof(info))
	_, _, _ = monitorInfo.Call(m, uintptr(unsafe.Pointer(&info)))
	// It never touches the taskbar or the end of the monitor, wherever the taskbar is.
	free, off := info.work, t.px(12)
	x := min(max((at.left+at.right-wide)/2, free.left+off), free.right-off-wide)
	top := min(max(at.top-off-high, free.top+off), free.bottom-off-high)
	_, _, _ = placeWindow.Call(uintptr(t.window), 0, uintptr(x), uintptr(top), uintptr(wide), uintptr(high), noOrder|noActivate)
	// A program that reads the screen aloud says this when the window opens.
	_, _, _ = setText.Call(uintptr(t.window), uintptr(unsafe.Pointer(text(t.shown.Spoken()))))
	_, _, _ = invalidate.Call(uintptr(t.window), 0, 0)
	for _, id := range ids {
		_, _, _ = invalidate.Call(uintptr(t.keys[id]), 0, 0)
	}
}

// whereIcon returns the place of the icon on the screen, or that of the pointer when Windows does not say it.
func (t *tray) whereIcon() rect {
	// The place of the icon, or of the pointer when the icon is one of those that the taskbar hides.
	who := struct {
		size   uint32
		window windows.HWND
		id     uint32
		guid   windows.GUID
	}{window: t.window, id: 1}
	who.size = uint32(unsafe.Sizeof(who))
	var at rect
	if bad, _, _ := whereIcon.Call(uintptr(unsafe.Pointer(&who)), uintptr(unsafe.Pointer(&at))); int32(bad) != 0 {
		var p point
		_, _, _ = getCursor.Call(uintptr(unsafe.Pointer(&p)))
		at = rect{p.x, p.y, p.x + 1, p.y + 1}
	}
	return at
}

// paint draws the window somewhere else first, and then all at once, so that nothing flickers.
func (t *tray) paint() {
	var p painting
	dc, _, _ := beginPaint.Call(uintptr(t.window), uintptr(unsafe.Pointer(&p)))
	defer endPaint.Call(uintptr(t.window), uintptr(unsafe.Pointer(&p)))
	var all rect
	_, _, _ = getClient.Call(uintptr(t.window), uintptr(unsafe.Pointer(&all)))
	memory, _, _ := createDC.Call(dc)
	defer deleteDC.Call(memory)
	bitmap, _, _ := createBitmap.Call(dc, uintptr(all.right), uintptr(all.bottom))
	defer dropObject.Call(bitmap)
	before, _, _ := selectObject.Call(memory, bitmap)
	defer selectObject.Call(memory, before)
	t.frame(memory, all, t.look.line, t.look.back)
	t.page(memory, true)
	const copies = 0xCC0020
	_, _, _ = copyBits.Call(dc, 0, 0, uintptr(all.right), uintptr(all.bottom), memory, 0, 0, copies)
}

// frame fills a box, with a line of one pixel around it.
func (t *tray) frame(dc uintptr, at rect, line, in colour) {
	for _, one := range []struct {
		at rect
		c  colour
	}{{at, line}, {rect{at.left + 1, at.top + 1, at.right - 1, at.bottom - 1}, in}} {
		b, _, _ := createBrush.Call(uintptr(one.c))
		_, _, _ = fillRect.Call(dc, uintptr(unsafe.Pointer(&one.at)), b)
		_, _, _ = dropObject.Call(b)
	}
}

// button draws one of the buttons. The one that helps has the colour of the product, and the others are quiet.
func (t *tray) button(d *drawn) {
	const isDown, hasFocus, noFocusLine = 0x1, 0x10, 0x200
	l := t.look
	back, ink, line := l.key, l.text, l.line
	if d.state&isDown != 0 {
		back = l.pressed
	}
	if d.id == actButton {
		back, ink, line = l.accent, l.on, l.accent
	}
	if d.state&hasFocus != 0 && d.state&noFocusLine == 0 {
		line = l.text
	}
	t.frame(uintptr(d.dc), d.at, line, back)
	label := ""
	switch {
	case d.id == openButton:
		label = "Open folder"
	case d.id == downButton:
		label = "Turn off"
	case t.shown.Do != nil:
		label = t.shown.Do.Label
	}
	p, err := windows.UTF16FromString(label)
	if err != nil || len(p) < 2 {
		return
	}
	const transparent = 1
	_, _, _ = setBackground.Call(uintptr(d.dc), transparent)
	_, _, _ = setTextColour.Call(uintptr(d.dc), uintptr(ink))
	_, _, _ = selectObject.Call(uintptr(d.dc), uintptr(t.fonts[keyFont]))
	_, _, _ = drawText.Call(uintptr(d.dc), uintptr(unsafe.Pointer(&p[0])), uintptr(len(p)-1), uintptr(unsafe.Pointer(&d.at)), oneLine|middle|centre|noPrefix)
}
