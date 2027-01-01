package signin

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/kanggu12/spoondrive/internal/system"
)

// pipe makes a pipe of which the browser gets one end, and hands both on: ours, and the number of theirs.
func pipe(theyRead bool) (ours *os.File, theirs windows.Handle, err error) {
	var read, write windows.Handle
	if err := windows.CreatePipe(&read, &write, nil, 1<<16); err != nil {
		return nil, 0, err
	}
	mine := read
	theirs = write
	if theyRead {
		mine, theirs = write, read
	}
	ours = os.NewFile(uintptr(mine), "browser")
	if err := windows.SetHandleInformation(theirs, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
		ours.Close()
		windows.CloseHandle(theirs)
		return nil, 0, err
	}
	return ours, theirs, nil
}

// openOnWindows opens the window. When this program ends, whatever the reason, its pipe does too, and the browser closes.
func openOnWindows(ctx context.Context, b Browser, _ string, hidden bool) (*Window, error) {
	profiles, err := where()
	if err != nil {
		return nil, err
	}
	profile := filepath.Join(profiles, strings.TrimSuffix(filepath.Base(b.Path), filepath.Ext(b.Path)))
	if err := os.MkdirAll(profile, 0o700); err != nil {
		return nil, err
	}
	if err := mark(profiles); err != nil {
		return nil, err
	}
	to, theirIn, err := pipe(true)
	if err != nil {
		return nil, err
	}
	from, theirOut, err := pipe(false)
	if err != nil {
		to.Close()
		windows.CloseHandle(theirIn)
		return nil, err
	}
	// In a terminal of an administrator the browser would start itself again, without the pipes.
	words := append(flags(profile, hidden), "--do-not-de-elevate", fmt.Sprintf("--remote-debugging-io-pipes=%d,%d", theirIn, theirOut))
	c := exec.Command(b.Path, append(append(words, extra()...), nothing)...)
	// Ctrl-C in the terminal reaches this process alone, which then closes the window in order.
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | system.Free(),
		AdditionalInheritedHandles: []syscall.Handle{syscall.Handle(theirIn), syscall.Handle(theirOut)}}
	said := &tail{}
	c.Stderr = said
	// A helper of the browser can hold on to this output after the browser is gone.
	c.WaitDelay = 2 * time.Second
	err = c.Start()
	// These ends are the browser's now. Ours have to be the only others, or its end is not noticed.
	windows.CloseHandle(theirIn)
	windows.CloseHandle(theirOut)
	if err != nil {
		to.Close()
		from.Close()
		return nil, err
	}
	return run(ctx, c, to, from, said, hidden)
}

// where is windowsProfiles. A test has another place.
var where = windowsProfiles

// windowsProfiles returns the folder of the profiles. A spoondrive on WSL has another one.
func windowsProfiles() (string, error) {
	local := os.Getenv("LOCALAPPDATA")
	if local == "" {
		return "", errors.New("LOCALAPPDATA is not set")
	}
	return filepath.Join(local, "spoondrive", "profile"), nil
}

func open(root, key string) (registry.Key, error) {
	return registry.OpenKey(map[string]registry.Key{"HKLM": registry.LOCAL_MACHINE, "HKCU": registry.CURRENT_USER, "HKCR": registry.CLASSES_ROOT}[root], key, registry.QUERY_VALUE)
}

// turnedOff says whether a switch of Windows is there and off.
func turnedOff(root, key, name string) bool {
	k, err := open(root, key)
	if err != nil {
		return false
	}
	defer k.Close()
	v, _, err := k.GetIntegerValue(name)
	return err == nil && v == 0
}

// setting returns a text that Windows has under a name, or as the default of a key.
func setting(root, key, name string) string {
	k, err := open(root, key)
	if err != nil {
		return ""
	}
	defer k.Close()
	v, _, _ := k.GetStringValue(name)
	return v
}

// hand gives a program that is about to start the two ends of the browser, and tells it their numbers.
func hand(c *exec.Cmd, to, from *os.File) error {
	for _, f := range []*os.File{to, from} {
		h := windows.Handle(f.Fd())
		if err := windows.SetHandleInformation(h, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
			return err
		}
		c.SysProcAttr.AdditionalInheritedHandles = append(c.SysProcAttr.AdditionalInheritedHandles, syscall.Handle(h))
		c.Args = append(c.Args, strconv.FormatUint(uint64(h), 10))
	}
	return nil
}
