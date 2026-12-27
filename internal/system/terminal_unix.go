//go:build !windows

package system

import (
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// IsTerminal says whether a person sits at the other end of a file.
func IsTerminal(f *os.File) bool {
	_, err := unix.IoctlGetTermios(int(f.Fd()), unix.TCGETS)
	return err == nil
}

// Columns is how wide a terminal is, and false for what is none.
func Columns(f *os.File) (int, bool) {
	size, err := unix.IoctlGetWinsize(int(f.Fd()), unix.TIOCGWINSZ)
	if err != nil {
		return 0, false
	}
	return int(size.Col), true
}

// Forget drops what was typed at a terminal and not read yet.
func Forget(f *os.File) { _ = unix.IoctlSetInt(int(f.Fd()), unix.TCFLSH, unix.TCIFLUSH) }

// Quiet lets a terminal show nothing of what is typed, and hand it on at once: one that puts lines together drops what
// is longer than 4,095 characters. The result puts it back.
func Quiet(f *os.File) (back func(), err error) {
	fd := int(f.Fd())
	was, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		return nil, err
	}
	quiet := *was
	quiet.Lflag &^= unix.ECHO | unix.ICANON
	quiet.Cc[unix.VMIN], quiet.Cc[unix.VTIME] = 1, 0
	if err := unix.IoctlSetTermios(fd, unix.TCSETS, &quiet); err != nil {
		return nil, err
	}
	return func() { _ = unix.IoctlSetTermios(fd, unix.TCSETS, was) }, nil
}

// OpenAtOnce opens a file for reading. A pipe would keep whoever opens it waiting for its other end.
func OpenAtOnce(name string) (*os.File, error) {
	return os.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}

// Space is how many bytes are free on the disk that a folder is on.
func Space(folder string) (int64, error) {
	var s syscall.Statfs_t
	err := syscall.Statfs(folder, &s)
	return int64(s.Bavail) * int64(s.Bsize), err
}

// Alone says whether the window of the terminal closes with this program. Here that is up to the terminal.
func Alone() bool { return false }
