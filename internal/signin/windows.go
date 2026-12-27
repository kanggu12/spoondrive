package signin

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
)

// powershell is on every Windows since 2016. The full path works also when the PATH of Windows
// does not reach into this Linux.
const powershell = "/mnt/c/Windows/System32/WindowsPowerShell/v1.0/powershell.exe"

// carrier starts the browser with two pipes of Windows and carries what goes through them to the
// standard input and output, which are all that a program of Windows shares with this Linux.
// When this Linux program ends, whatever the reason, its pipe does too, and the browser closes.
// %[1]s is the path of the browser, and %[2]s its flags with the page. Both are Base64, so that
// nothing in them is ever read as a part of the script: PowerShell ends a text at typographic
// quotes too.
const carrier = `$ErrorActionPreference = 'Stop'
$path = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('%[1]s'))
$flags = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('%[2]s'))
$to = New-Object IO.Pipes.AnonymousPipeServerStream('Out', 'Inheritable')
$from = New-Object IO.Pipes.AnonymousPipeServerStream('In', 'Inheritable')
$profiles = Join-Path $env:LOCALAPPDATA 'spoondrive\browser'
$mine = Join-Path $profiles ([IO.Path]::GetFileNameWithoutExtension($path))
$null = New-Item -ItemType Directory -Force $mine
$null = New-Item -ItemType File -Force (Join-Path $profiles '.spoondrive')
$start = New-Object Diagnostics.ProcessStartInfo
$start.FileName = $path
$start.UseShellExecute = $false
$start.Arguments = '"--user-data-dir=' + $mine + '" --remote-debugging-io-pipes=' + $to.GetClientHandleAsString() + ',' + $from.GetClientHandleAsString() + ' ' + $flags
$browser = [Diagnostics.Process]::Start($start)
$to.DisposeLocalCopyOfClientHandle()
$from.DisposeLocalCopyOfClientHandle()
$in = [Console]::OpenStandardInput().CopyToAsync($to)
$out = $from.CopyToAsync([Console]::OpenStandardOutput())
$null = [Threading.Tasks.Task]::WaitAny([Threading.Tasks.Task[]]($in, $out))
$to.Dispose()
$out.Wait()
`

// openOnWindows opens the window with a browser of Windows.
func openOnWindows(ctx context.Context, b Browser, _ string, hidden bool) (*Window, error) {
	path, err := toWindows(b.Path)
	if err != nil {
		return nil, err
	}
	// In a terminal of an administrator the browser would start itself again, without the pipes.
	rest := []string{"--do-not-de-elevate"}
	for _, f := range flags("", hidden) {
		if !strings.HasPrefix(f, "--user-data-dir") {
			rest = append(rest, f)
		}
	}
	rest = append(rest, extra()...)
	c := exec.Command(shell(), "-NoProfile", "-NonInteractive", "-EncodedCommand",
		encoded(fmt.Sprintf(carrier, base64.StdEncoding.EncodeToString([]byte(path)),
			base64.StdEncoding.EncodeToString([]byte(strings.Join(append(rest, nothing), " "))))))
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// PowerShell warns about a folder that Windows cannot be in.
	c.Dir = "/mnt/c"
	said := &tail{}
	c.Stderr = said
	// A helper of the browser can hold on to this output after the browser is gone.
	c.WaitDelay = 2 * time.Second
	to, err := c.StdinPipe()
	if err != nil {
		return nil, err
	}
	from, err := c.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := c.Start(); err != nil {
		return nil, err
	}
	return run(ctx, c, to, from, said, hidden)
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
	c.Dir = "/mnt/c"
	return c
}

// WindowsClipboard is the program that puts what it reads on the clipboard of Windows.
func WindowsClipboard() *exec.Cmd {
	c := exec.Command(shell(), "-NoProfile", "-NonInteractive", "-STA", "-EncodedCommand", encoded(copier))
	c.Dir = "/mnt/c"
	return c
}

// extra are flags for a browser under test, such as the one that shows no window.
func extra() []string { return strings.Fields(os.Getenv("SPOONDRIVE_BROWSER_FLAGS")) }

func shell() string {
	if _, err := os.Stat(powershell); err == nil {
		return powershell
	}
	return "powershell.exe"
}

// encoded writes a script the way PowerShell takes it without any rules for quotes.
func encoded(script string) string {
	var b []byte
	for _, u := range utf16.Encode([]rune(script)) {
		b = append(b, byte(u), byte(u>>8))
	}
	return base64.StdEncoding.EncodeToString(b)
}

// toWindows writes a path the way Windows does.
func toWindows(p string) (string, error) {
	out, err := exec.Command("wslpath", "-w", p).Output()
	return strings.TrimSpace(string(out)), err
}

// windowsProfiles returns the folder of the profiles on Windows, as this Linux sees it.
func windowsProfiles() (string, error) {
	c := exec.Command(shell(), "-NoProfile", "-NonInteractive", "-Command", "[Console]::OutputEncoding=[Text.Encoding]::UTF8; Join-Path $env:LOCALAPPDATA 'spoondrive\\browser'")
	c.Dir = "/mnt/c"
	out, err := c.Output()
	if err != nil {
		return "", err
	}
	at, err := exec.Command("wslpath", "-u", strings.TrimSpace(string(out))).Output()
	return strings.TrimSpace(string(at)), err
}
