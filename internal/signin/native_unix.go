//go:build !windows

package signin

import (
	"context"
	"os"
	"os/exec"
	"strings"

	"github.com/kanggu12/spoondrive/internal/system"
)

// openOnWindows opens the window with a browser of Windows.
func openOnWindows(ctx context.Context, b Browser, _ string, hidden bool) (*Window, error) {
	path, err := ToWindows(b.Path)
	if err != nil {
		return nil, err
	}
	return carry(ctx, path, hidden)
}

// windowsProfiles returns the folder of the profiles on Windows, as this Linux sees it.
func windowsProfiles() (string, error) {
	c := exec.Command(shell(), "-NoProfile", "-NonInteractive", "-Command", "[Console]::OutputEncoding=[Text.Encoding]::UTF8; Join-Path $env:LOCALAPPDATA 'spoondrive\\browser'")
	c.Dir = InWindows(`C:\`)
	system.Apart(c)
	out, err := c.Output()
	if err != nil {
		return "", err
	}
	return fromWindows(strings.TrimSpace(string(out)))
}

// turnedOff says whether a switch of Windows is there and off.
func turnedOff(root, key, name string) bool { return off(registry(root+`\`+key, "/v", name)) }

// setting returns a text that Windows has under a name, or as the default of a key.
func setting(root, key, name string) string {
	if name == "" {
		return value(registry(root+`\`+key, "/ve"))
	}
	return value(registry(root+`\`+key, "/v", name))
}

// off reads a switch out of what reg.exe says.
func off(said string) bool {
	_, v, found := strings.Cut(said, "REG_DWORD")
	return found && strings.TrimSpace(v) == "0x0"
}

// registry asks Windows for a setting, and returns what its program for that says.
func registry(args ...string) string {
	c := exec.Command(InWindows(`C:\Windows\System32\reg.exe`), append([]string{"query"}, args...)...)
	c.Dir = InWindows(`C:\`)
	system.Apart(c)
	out, _ := c.Output()
	return string(out)
}

// value takes the value out of what reg.exe says: a line with a name, a type and the value.
func value(said string) string {
	for line := range strings.Lines(said) {
		if _, v, found := strings.Cut(line, "REG_SZ"); found {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// hand gives a program that is about to start the two ends of the browser, and tells it their numbers.
func hand(c *exec.Cmd, to, from *os.File) error {
	c.ExtraFiles = []*os.File{to, from}
	c.Args = append(c.Args, "3", "4")
	return nil
}
