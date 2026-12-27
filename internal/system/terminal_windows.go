package system

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// IsTerminal says whether a person sits at the other end of a file.
func IsTerminal(f *os.File) bool {
	var mode uint32
	return windows.GetConsoleMode(windows.Handle(f.Fd()), &mode) == nil
}

// Columns is how wide a terminal is, and false for what is none. It also has the terminal understand colours, which the
// old one of Windows does only when it is asked to.
func Columns(f *os.File) (int, bool) {
	h := windows.Handle(f.Fd())
	var mode uint32
	if windows.GetConsoleMode(h, &mode) != nil {
		return 0, false
	}
	_ = windows.SetConsoleMode(h, mode|windows.ENABLE_PROCESSED_OUTPUT|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING)
	var size windows.ConsoleScreenBufferInfo
	if windows.GetConsoleScreenBufferInfo(h, &size) != nil {
		return 0, true
	}
	return int(size.Window.Right-size.Window.Left) + 1, true
}

// Forget drops what was typed at a terminal and not read yet.
func Forget(f *os.File) { _ = windows.FlushConsoleInputBuffer(windows.Handle(f.Fd())) }

// Quiet lets a terminal show nothing of what is typed, and hand it on at once. The result puts it back.
func Quiet(f *os.File) (back func(), err error) {
	h := windows.Handle(f.Fd())
	var was uint32
	if err := windows.GetConsoleMode(h, &was); err != nil {
		return nil, err
	}
	if err := windows.SetConsoleMode(h, was&^(windows.ENABLE_ECHO_INPUT|windows.ENABLE_LINE_INPUT)); err != nil {
		return nil, err
	}
	return func() { _ = windows.SetConsoleMode(h, was) }, nil
}

// OpenAtOnce opens a file for reading.
func OpenAtOnce(name string) (*os.File, error) { return os.Open(name) }

// Space is how many bytes are free for this person on the disk that a folder is on.
func Space(folder string) (int64, error) {
	name, err := windows.UTF16PtrFromString(folder)
	if err != nil {
		return 0, err
	}
	var free uint64
	err = windows.GetDiskFreeSpaceEx(name, &free, nil, nil)
	return int64(free), err
}

var consoleProcesses = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleProcessList")

// Alone says whether the window of the terminal was opened for this program, and closes with it. That is so after a
// double-click.
func Alone() bool {
	var all [2]uint32
	n, _, _ := consoleProcesses.Call(uintptr(unsafe.Pointer(&all[0])), uintptr(len(all)))
	return n == 1
}
