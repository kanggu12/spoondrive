package tray

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/kanggu12/spoondrive/internal/service"
)

// Options is what the icon stands for.
type Options struct {
	Version string
	// Status asks the drive how it is. With ErrOver the icon ends.
	Status func() (service.Status, error)
	// Wanted says whether the icon should go on being there. It is asked when the drive does not answer.
	Wanted func() bool
	// Do runs a command of spoondrive, and returns what went wrong.
	Do func(words ...string) error
	// Open shows a folder in Explorer.
	Open func(folder string) error
}

const (
	// calm is how long there is between two looks at the drive, and close how long while somebody has the window open.
	calm, close = 3 * time.Second, time.Second
	// told is how long the window shows what went wrong with a button.
	told = 30 * time.Second
)

// silent is how long the drive may say nothing until the icon says so: between an end and a new start are a few seconds. After stopped it counts as
// one that has ended for good. Before that it gets a minute to answer and is started again then, which takes up to 80 seconds together.
var silent, stopped = 15 * time.Second, 90 * time.Second

// className is how others find the window: another icon that would be the second one, and whoever wants it to end.
const className = "spoondrive.tray"

// Messages to the window itself.
const (
	fromIcon = wmApp + iota
	news
)

// The buttons.
const (
	actButton = 100 + iota
	openButton
	downButton
)

// tray is the icon and its window. All of it but news belongs to one thread, as Windows wants.
type tray struct {
	Options
	ctx    context.Context
	window windows.HWND
	keys   map[int]windows.HWND
	// taskbar is the message that says that the taskbar is a new one, which has no icons yet.
	taskbar uint32
	icon    windows.Handle
	// logo is the picture in the window.
	logo windows.Handle
	// has is whether the taskbar has the icon.
	has    bool
	look   look
	bar    bool
	dpi    int32
	fonts  [4]windows.Handle
	folder string
	shown  View
	// hidden is when the window went away. A press on the icon takes it away first, and must not bring it back then.
	hidden time.Time
	// places are the buttons that have a place in the window, also when one of them is not there at the moment.
	places []int
	// beside is where the icon was when the window opened. It stays there while it is open, also when Windows has hidden the icon again by then.
	beside rect

	// next is what the other goroutines have for the window.
	next atomic.Pointer[View]
	at   atomic.Pointer[string]
	said atomic.Pointer[trouble]
	open atomic.Bool
	// busy is whether a command of a button runs.
	busy atomic.Bool
	ask  chan struct{}
}

// trouble is what went wrong with a button, and when.
type trouble struct {
	text string
	when time.Time
}

// scale is the least that the window is drawn for. A test has no other way to a monitor with more pixels.
var scale int32

// the one of this process, for Windows calls a function that knows nothing else.
var the *tray

// ErrThere means that the icon is there already.
var ErrThere = errors.New("the icon is there already")

// ErrOver means that this icon is not wanted any more: somebody has hidden it, or the drive has another version by now and brings its own.
var ErrOver = errors.New("the icon is over")

// Run shows the icon until ctx ends, somebody closes it, or nobody wants it any more.
func Run(ctx context.Context, o Options) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	// Two that start at the same moment do not find the window of each other. Windows lets go of this when the program ends.
	only, err := windows.CreateMutex(nil, false, text(`Local\spoondrive.tray`))
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		_ = windows.CloseHandle(only)
		return ErrThere
	}
	if err == nil {
		defer windows.CloseHandle(only)
	}
	// Without this, Windows draws everything small and makes it larger, which looks blurred.
	const eachMonitor = ^uintptr(3)
	_, _, _ = beAware.Call(eachMonitor)
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	t := &tray{Options: o, ctx: ctx, keys: map[int]windows.HWND{}, ask: make(chan struct{}, 1)}
	the = t
	id, _, _ := registerMessage.Call(uintptr(unsafe.Pointer(text("TaskbarCreated"))))
	t.taskbar = uint32(id)
	if err := t.create(); err != nil {
		return err
	}
	go t.watch()
	go func() {
		<-ctx.Done()
		_, _, _ = post.Call(uintptr(t.window), wmClose, 0, 0)
	}()
	for {
		var m message
		if more, _, err := getMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0); int32(more) < 0 {
			return fmt.Errorf("no messages: %w", err)
		} else if more == 0 {
			return nil
		}
		// The keys Tab, Enter and Esc do in it what they do in every dialog.
		if is, _, _ := isForDialog.Call(uintptr(t.window), uintptr(unsafe.Pointer(&m))); is != 0 {
			continue
		}
		_, _, _ = translate.Call(uintptr(unsafe.Pointer(&m)))
		_, _, _ = dispatch.Call(uintptr(unsafe.Pointer(&m)))
	}
}

// find returns the window of an icon that is there.
func find() uintptr {
	at, _, _ := findWindow.Call(uintptr(unsafe.Pointer(text(className))), 0)
	return at
}

// Close ends the icon, if there is one, and waits until its program is gone: nobody can put a new one in its place before that.
func Close(most time.Duration) error {
	at := find()
	if at == 0 {
		return nil
	}
	var id uint32
	if _, err := windows.GetWindowThreadProcessId(windows.HWND(at), &id); err != nil {
		return nil
	}
	of, err := windows.OpenProcess(windows.SYNCHRONIZE, false, id)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(of)
	_, _, _ = post.Call(at, wmClose, 0, 0)
	if got, err := windows.WaitForSingleObject(of, uint32(most.Milliseconds())); err != nil || got != windows.WAIT_OBJECT_0 {
		return errors.Join(errors.New("the icon does not end"), err)
	}
	return nil
}

// Here says whether the icon is there.
func Here() bool { return find() != 0 }

// watch asks the drive how it is, and ends the icon when nobody wants it any more.
func (t *tray) watch() {
	heard := time.Now()
	// missed is how many looks in a row had no answer. The time alone says little after the computer has slept.
	missed := 0
	var last service.Status
	for {
		st, err := t.Status()
		if err == nil {
			heard, last, missed = time.Now(), st, 0
		} else if errors.Is(err, ErrOver) || !t.Wanted() {
			_, _, _ = post.Call(uintptr(t.window), wmClose, 0, 0)
			return
		}
		if err != nil {
			missed++
		}
		if quiet := time.Since(heard); err == nil || quiet > silent && missed > 2 {
			v := Of(last, err != nil)
			if err != nil && quiet < stopped {
				v = Silent()
			}
			if s := t.said.Load(); s != nil && time.Since(s.when) < told {
				v.Detail = s.text
			}
			if t.busy.Load() {
				v.Do = nil
			}
			folder := last.Folder
			t.at.Store(&folder)
			t.next.Store(&v)
			_, _, _ = post.Call(uintptr(t.window), news, 0, 0)
		}
		every := calm
		if t.open.Load() {
			every = close
		}
		select {
		case <-t.ctx.Done():
			return
		case <-t.ask:
		case <-time.After(every):
		}
	}
}

// soon has watch look at once.
func (t *tray) soon() {
	select {
	case t.ask <- struct{}{}:
	default:
	}
}

// create makes the window, which nobody sees yet, and its buttons.
func (t *tray) create() error {
	var self windows.Handle
	if err := windows.GetModuleHandleEx(0, nil, &self); err != nil {
		return err
	}
	const arrow, dropShadow = 32512, 0x20000
	cursor, _, _ := loadCursor.Call(0, arrow)
	c := class{style: dropShadow, answer: windows.NewCallback(answer), instance: self, cursor: windows.Handle(cursor), name: text(className)}
	c.size = uint32(unsafe.Sizeof(c))
	if ok, _, err := registerClass.Call(uintptr(unsafe.Pointer(&c))); ok == 0 && !errors.Is(err, windows.ERROR_CLASS_ALREADY_EXISTS) {
		return fmt.Errorf("no kind of window: %w", err)
	}
	const popup, clipChildren, toolWindow, topmost, asDialog = 0x80000000, 0x02000000, 0x80, 0x8, 0x10000
	w, _, err := createWindow.Call(toolWindow|topmost|asDialog, uintptr(unsafe.Pointer(text(className))), uintptr(unsafe.Pointer(text("spoondrive"))), popup|clipChildren, 0, 0, 10, 10, 0, 0, uintptr(self), 0)
	if w == 0 {
		return fmt.Errorf("no window: %w", err)
	}
	t.window = windows.HWND(w)
	// Windows 11 makes the corners round by itself.
	const corners, square = 33, 1
	how := uint32(square)
	_, _, _ = windowProperty.Call(w, corners, uintptr(unsafe.Pointer(&how)), unsafe.Sizeof(how))
	const child, visible, tabStop, drawnByOwner = 0x40000000, 0x10000000, 0x10000, 0xB
	for id, label := range map[int]string{actButton: "", openButton: "Open folder", downButton: "Turn off"} {
		k, _, err := createWindow.Call(0, uintptr(unsafe.Pointer(text("BUTTON"))), uintptr(unsafe.Pointer(text(label))), child|visible|tabStop|drawnByOwner, 0, 0, 10, 10, w, uintptr(id), uintptr(self), 0)
		if k == 0 {
			return fmt.Errorf("no button: %w", err)
		}
		t.keys[id] = windows.HWND(k)
	}
	t.shown = View{Title: "Looking at the drive"}
	t.restyle()
	// The taskbar can be slow after a sign-in, and does not take an icon until it is there.
	const again, every = 1, 2000
	_, _, _ = setTimer.Call(w, again, every, 0)
	return nil
}

// restyle reads the colours and the scale again, and makes all that depends on them.
func (t *tray) restyle() {
	t.look, t.bar = looks()
	dpi, _, _ := dpiOfWindow.Call(uintptr(t.window))
	t.dpi = max(96, int32(dpi), scale)
	for i, f := range []struct{ size, weight int32 }{{13, 400}, {16, 600}, {12, 400}, {13, 600}} {
		if t.fonts[i] != 0 {
			_, _, _ = dropObject.Call(uintptr(t.fonts[i]))
		}
		const clear, anyPitch = 5, 0
		h, _, _ := createFont.Call(uintptr(-t.px(f.size)), 0, 0, 0, uintptr(f.weight), 0, 0, 0, 1, 0, 0, clear, anyPitch, uintptr(unsafe.Pointer(text("Segoe UI"))))
		t.fonts[i] = windows.Handle(h)
	}
	if t.logo != 0 {
		_, _, _ = destroyIcon.Call(uintptr(t.logo))
	}
	// The one in the window is for the colour of the window, and not for that of the taskbar.
	t.logo, _ = picture(Fine, t.look.back == light.back, int(t.px(20)))
	t.show()
}

// px is a length for the scale of the monitor.
func (t *tray) px(n int32) int32 { return (n*t.dpi + 48) / 96 }

// show puts the icon into the taskbar, or changes the one that is there.
func (t *tray) show() {
	const small = 49
	want, _, _ := metricFor.Call(small, uintptr(t.dpi))
	icon, err := picture(t.shown.Mark, t.bar, max(16, int(want)))
	if err != nil {
		return
	}
	const withMessage, withIcon, withTip, showTip = 1, 2, 4, 0x80
	i := t.item()
	i.flags, i.message, i.icon = withMessage|withIcon|withTip|showTip, fromIcon, icon
	tip := windows.StringToUTF16(t.shown.Tip())
	copy(i.tip[:len(i.tip)-1], tip)
	const add, modify, setVersion = 0, 1, 4
	if t.has {
		ok, _, _ := notify.Call(modify, uintptr(unsafe.Pointer(&i)))
		t.has = ok != 0
	}
	if !t.has {
		if ok, _, _ := notify.Call(add, uintptr(unsafe.Pointer(&i))); ok != 0 {
			t.has = true
			i.version = 4
			_, _, _ = notify.Call(setVersion, uintptr(unsafe.Pointer(&i)))
		}
	}
	if t.icon != 0 {
		_, _, _ = destroyIcon.Call(uintptr(t.icon))
	}
	t.icon = icon
}

func (t *tray) item() item {
	i := item{window: t.window, id: 1}
	i.size = uint32(unsafe.Sizeof(i))
	return i
}

// answer is what Windows calls for everything that happens to the window.
func answer(w windows.HWND, what uint32, wide, long uintptr) uintptr {
	t := the
	if t.window == 0 {
		// It is being made.
		r, _, _ := defaultAnswer.Call(uintptr(w), uintptr(what), wide, long)
		return r
	}
	switch what {
	case t.taskbar:
		t.has = false
		t.show()
		return 0
	case fromIcon:
		const selected, byKey = wmUser, wmUser + 1
		switch uint32(long & 0xffff) {
		case selected, wmContextMenu:
			t.toggle()
		case byKey:
			// Explorer says this twice for Enter, and the second one would close it again.
			if !t.open.Load() {
				t.toggle()
			}
		}
		return 0
	case news:
		t.take()
		return 0
	case wmTimer:
		if !t.has {
			t.show()
		}
		return 0
	case wmActivate:
		if wide&0xffff == 0 {
			t.hide()
		}
		return 0
	case wmSettings, wmDisplay, wmDpi:
		t.restyle()
		if t.open.Load() {
			t.arrange()
		}
		return 0
	case wmErase:
		return 1
	case wmPaint:
		t.paint()
		return 0
	case wmDrawItem:
		// Windows hands over a number that is the place of it.
		t.button(*(**drawn)(unsafe.Pointer(&long)))
		return 1
	case wmCommand:
		t.press(int(wide & 0xffff))
		return 0
	case wmClose:
		_, _, _ = destroyWindow.Call(uintptr(w))
		return 0
	case wmDestroy:
		i := t.item()
		const remove = 2
		_, _, _ = notify.Call(remove, uintptr(unsafe.Pointer(&i)))
		_, _, _ = quit.Call(0)
		return 0
	}
	r, _, _ := defaultAnswer.Call(uintptr(w), uintptr(what), wide, long)
	return r
}

// take shows what watch has found.
func (t *tray) take() {
	v := t.next.Load()
	if v == nil {
		return
	}
	if at := t.at.Load(); at != nil {
		t.folder = *at
	}
	mark, tip := t.shown.Mark, t.shown.Tip()
	t.shown = *v
	if mark != v.Mark || tip != v.Tip() {
		t.show()
	}
	if t.open.Load() {
		t.arrange()
	}
}

// toggle opens the window, or closes the one that is open.
func (t *tray) toggle() {
	if t.open.Load() {
		t.hide()
		return
	}
	// The press has taken the window away a moment ago, because it was outside of it.
	if time.Since(t.hidden) < 300*time.Millisecond {
		return
	}
	t.beside, t.places = t.whereIcon(), nil
	t.arrange()
	t.open.Store(true)
	t.soon()
	const shown = 5
	_, _, _ = showWindow.Call(uintptr(t.window), shown)
	_, _, _ = setForeground.Call(uintptr(t.window))
	// The line around the button that has the keyboard is for somebody who came here with it, and not for the pointer.
	const changeCues, asLastUsed = 0x127, 3
	_, _, _ = send.Call(uintptr(t.window), changeCues, asLastUsed, 0)
	first := t.keys[openButton]
	if t.shown.Do != nil {
		first = t.keys[actButton]
	} else if t.shown.Down {
		// Nothing can be opened, and the button for it is not there. Enter does nothing then, and Tab leads to the one that is.
		first = t.window
	}
	_, _, _ = setFocus.Call(uintptr(first))
}

func (t *tray) hide() {
	if !t.open.Load() {
		return
	}
	t.open.Store(false)
	t.hidden = time.Now()
	_, _, _ = showWindow.Call(uintptr(t.window), 0)
}

// press does what a button is for. Enter and Esc arrive as the buttons 1 and 2.
func (t *tray) press(id int) {
	const enter, escape = 1, 2
	switch id {
	case enter:
		// Buttons that are drawn here are none that Enter presses by itself. It is for the one that has the keyboard.
		at, _, _ := getFocus.Call()
		for id, k := range t.keys {
			if uintptr(k) == at {
				t.press(id)
				return
			}
		}
	case escape:
		t.hide()
	case openButton:
		t.hide()
		folder := t.folder
		go func() { t.failed(t.Open(folder)) }()
	case downButton:
		t.run("down")
	case actButton:
		if t.shown.Do != nil {
			// A window of a browser comes up for a sign-in, and has to get in front of all others.
			const anybody = 0xffffffff
			_, _, _ = letForeground.Call(anybody)
			t.run(t.shown.Do.Words...)
		}
	}
}

// run runs a command, one at a time. The window says what goes on, and what went wrong.
func (t *tray) run(words ...string) {
	if !t.busy.CompareAndSwap(false, true) {
		return
	}
	t.shown.Do = nil
	t.arrange()
	go func() {
		err := t.Do(words...)
		t.busy.Store(false)
		t.failed(err)
		t.soon()
	}()
}

func (t *tray) failed(err error) {
	if err == nil {
		t.said.Store(nil)
		return
	}
	t.said.Store(&trouble{sentence(strings.TrimPrefix(err.Error(), "spoondrive: ")), time.Now()})
	t.soon()
}
