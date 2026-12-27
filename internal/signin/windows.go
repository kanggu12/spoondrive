package signin

import (
	"encoding/base64"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"unicode/utf16"
)

// powershell is on every Windows since 2016. The full path works also when the PATH of Windows
// does not reach into this Linux.
const powershell = `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`

// OnWindows says whether programs of Windows are at hand: on Windows itself, and on a Linux that is a part of it.
func OnWindows() bool { return runtime.GOOS == "windows" || OnWSL() }

// OnWSL says whether this Linux is a part of Windows, with programs of Windows at hand.
func OnWSL() bool {
	_, err := os.Stat("/proc/sys/fs/binfmt_misc/WSLInterop")
	if err != nil {
		// Newer versions register it under this name when systemd runs.
		_, err = os.Stat("/proc/sys/fs/binfmt_misc/WSLInterop-late")
	}
	return err == nil
}

// InWindows returns a path on the disk C: of Windows as this system has it.
func InWindows(p string) string {
	if runtime.GOOS == "windows" {
		return p
	}
	return "/mnt/c" + strings.TrimRight(strings.ReplaceAll(strings.TrimPrefix(p, "C:"), `\`, "/"), "/")
}

// copier puts what it reads on the clipboard of Windows, and keeps it out of the history that
// Windows has of it and out of the person's other computers.
const copier = `$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Windows.Forms
$data = New-Object Windows.Forms.DataObject
$data.SetData('UnicodeText', [Console]::In.ReadToEnd())
$data.SetData('ExcludeClipboardContentFromMonitorProcessing', (New-Object IO.MemoryStream(, [byte[]](1, 0, 0, 0))))
[Windows.Forms.Clipboard]::SetDataObject($data, $true, 20, 100)
`

// PowerShell is Windows with a script to run, for what a Linux program cannot do there.
func PowerShell(script string) *exec.Cmd {
	c := exec.Command(shell(), "-NoProfile", "-NonInteractive", "-EncodedCommand", encoded(script))
	c.Dir = InWindows(`C:\`)
	return c
}

// WindowsClipboard is the program that puts what it reads on the clipboard of Windows.
func WindowsClipboard() *exec.Cmd {
	c := exec.Command(shell(), "-NoProfile", "-NonInteractive", "-STA", "-EncodedCommand", encoded(copier))
	c.Dir = InWindows(`C:\`)
	return c
}

// extra are flags for a browser under test, such as the one that shows no window.
func extra() []string { return strings.Fields(os.Getenv("SPOONDRIVE_BROWSER_FLAGS")) }

func shell() string {
	if at := InWindows(powershell); exists(at) {
		return at
	}
	return "powershell.exe"
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// encoded writes a script the way PowerShell takes it without any rules for quotes.
func encoded(script string) string {
	var b []byte
	for _, u := range utf16.Encode([]rune(script)) {
		b = append(b, byte(u), byte(u>>8))
	}
	return base64.StdEncoding.EncodeToString(b)
}

// ToWindows writes a path the way Windows does.
func ToWindows(p string) (string, error) { return translate("-w", p) }

// fromWindows writes a path of Windows the way this system does.
func fromWindows(p string) (string, error) { return translate("-u", p) }

func translate(how, p string) (string, error) {
	if runtime.GOOS == "windows" {
		return p, nil
	}
	out, err := exec.Command("wslpath", how, p).Output()
	return strings.TrimSpace(string(out)), err
}
