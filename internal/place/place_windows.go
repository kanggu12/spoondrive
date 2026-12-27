package place

import (
	"errors"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"
)

// usual returns the places for somebody with this home folder. Windows has one folder for what programs keep on
// this computer, and nobody but the person and the administrators can read it.
func usual(home string) Places {
	local := os.Getenv("LOCALAPPDATA")
	if !filepath.IsAbs(local) {
		local = filepath.Join(home, "AppData", "Local")
	}
	dir := filepath.Join(local, "spoondrive")
	return Places{
		Home:   home,
		Config: filepath.Join(dir, "config.json"),
		State:  dir,
		Copies: filepath.Join(dir, "copies"),
		Socket: filepath.Join(dir, "socket"),
	}
}

// Runtime returns "": Windows has no folder of its own for sockets.
func Runtime() string { return "" }

// hold waits for the lock on an open file. Closing the file gives it back.
func hold(f *os.File) error {
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &windows.Overlapped{})
}

// replace puts a file in the place of another one, in one step. Windows refuses that while somebody reads the old one,
// and that never takes long.
func replace(from, to string) (err error) {
	for until := time.Now().Add(2 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		err = os.Rename(from, to)
		if err == nil || time.Now().After(until) ||
			!errors.Is(err, windows.ERROR_ACCESS_DENIED) && !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			return err
		}
	}
}
