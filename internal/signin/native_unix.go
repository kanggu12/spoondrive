//go:build !windows

package signin

import (
	"context"
	"encoding/base64"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/kanggu12/spoondrive/internal/system"
)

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
	path, err := ToWindows(b.Path)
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
	system.Apart(c)
	// PowerShell warns about a folder that Windows cannot be in.
	c.Dir = InWindows(`C:\`)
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
