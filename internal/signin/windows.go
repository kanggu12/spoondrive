package signin

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/kanggu12/spoondrive/internal/system"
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

// carrier starts the browser with two pipes of Windows and carries what goes through them to the
// standard input and output, which are all that a program of Windows shares with this Linux.
// When this Linux program ends, whatever the reason, its pipe does too, and the browser closes.
// All Linux systems of one person on Windows have the same profile there. A window that one of them has left open after a
// sign-in closes for the next one, and one that is closing, or that has no window, gets the time to end by itself.
// The browser has a file "lockfile" as long as it has the profile, which a busy computer takes up to 20 seconds to give
// back after the window has closed. Its helpers get its standard output and can live even longer. So that is not the one
// of this script, whose end says that the window is over.
// %[1]s is the path of the browser, and %[2]s its flags with the page. Both are Base64, so that
// nothing in them is ever read as a part of the script: PowerShell ends a text at typographic
// quotes too. Without the second line, what it writes last is the state of a progress bar, as XML.
const carrier = `$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$path = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('%[1]s'))
$flags = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('%[2]s'))
$to = New-Object IO.Pipes.AnonymousPipeServerStream('Out', 'Inheritable')
$from = New-Object IO.Pipes.AnonymousPipeServerStream('In', 'Inheritable')
$profiles = Join-Path $env:LOCALAPPDATA 'spoondrive\browser'
$mine = Join-Path $profiles ([IO.Path]::GetFileNameWithoutExtension($path))
$null = New-Item -ItemType Directory -Force $mine
$null = New-Item -ItemType File -Force (Join-Path $profiles '.spoondrive')
$lock = Join-Path $mine 'lockfile'
if (Test-Path -LiteralPath $lock) {
  foreach ($one in Get-CimInstance Win32_Process -Filter "Name='$([IO.Path]::GetFileName($path))'") {
    if ($one.ExecutablePath -ne $path -or -not "$($one.CommandLine)".Contains($mine) -or $one.CommandLine.Contains('--type=')) { continue }
    $other = Get-Process -Id $one.ProcessId -ErrorAction SilentlyContinue
    if (-not $other) { continue }
    $most = 5000
    if ($other.MainWindowTitle -like 'You are signed in*') { $null = $other.CloseMainWindow(); $most = 25000 }
    if (-not $other.MainWindowTitle) { $most = 25000 }
    $end = [DateTime]::Now.AddMilliseconds($most)
    while ((Test-Path -LiteralPath $lock) -and -not $other.WaitForExit(50)) {
      if ([DateTime]::Now -gt $end) {
        [Console]::Error.WriteLine('another sign-in window of spoondrive is open, maybe from another Linux system on this computer. Go on in it, or close it')
        exit 1
      }
    }
  }
}
$start = New-Object Diagnostics.ProcessStartInfo
$start.FileName = $path
$start.UseShellExecute = $false
$start.RedirectStandardInput = $true
$start.RedirectStandardOutput = $true
$start.Arguments = '"--user-data-dir=' + $mine + '" --remote-debugging-io-pipes=' + $to.GetClientHandleAsString() + ',' + $from.GetClientHandleAsString() + ' ' + $flags
$browser = [Diagnostics.Process]::Start($start)
$null = $browser.StandardOutput.BaseStream.CopyToAsync([IO.Stream]::Null)
$to.DisposeLocalCopyOfClientHandle()
$from.DisposeLocalCopyOfClientHandle()
$in = [Console]::OpenStandardInput().CopyToAsync($to)
$out = $from.CopyToAsync([Console]::OpenStandardOutput())
$null = [Threading.Tasks.Task]::WaitAny([Threading.Tasks.Task[]]($in, $out))
$to.Dispose()
$out.Wait()
$end = [DateTime]::Now.AddSeconds(5)
while ((Test-Path -LiteralPath $lock) -and [DateTime]::Now -lt $end -and -not $browser.WaitForExit(50)) { }
`

// carry opens a window on Windows for a Linux that is a part of it. path is that of the browser.
func carry(ctx context.Context, path string, hidden bool) (*Window, error) {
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
	theirIn, to, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	from, theirOut, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	c.Stdin, c.Stdout = theirIn, theirOut
	err = c.Start()
	theirIn.Close()
	theirOut.Close()
	if err != nil {
		return nil, err
	}
	return run(ctx, c, to, from, said, hidden)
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
