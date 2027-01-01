package cli

import (
	"encoding/base64"
	"os/exec"

	"github.com/kanggu12/spoondrive/internal/signin"
)

// picksAgain picks a file in the window of Explorer that has just opened, if Explorer has not done that. The first time that it shows a folder it forgets
// which file it was asked for: the window comes with nothing picked. That is so for each way to ask it (/select, and SHOpenFolderAndSelectItems). Once
// the window is there, this asks the window itself. Where something is picked it changes nothing. at is the path in Windows.
func picksAgain(at string) *exec.Cmd {
	// The path is in it as a number, so that nothing in a name means anything to PowerShell.
	return signin.PowerShell(`$at = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('` + base64.StdEncoding.EncodeToString([]byte(at)) + `'))
$folder = [IO.Path]::GetDirectoryName($at); $name = [IO.Path]::GetFileName($at); $shell = New-Object -ComObject Shell.Application
# A window says the long name of its folder, also when it was asked for one such as C:\Users\RUNNER~1.
$long = $shell.NameSpace($folder); if ($long) { $folder = $long.Self.Path }
$calm = 0
# A computer that has just started can take half a minute for its first window.
for ($n = 0; $n -lt 160 -and $calm -lt 3; $n++) {
  Start-Sleep -Milliseconds 250
  $there = $false; $empty = $false
  foreach ($w in @($shell.Windows())) {
    try {
      if ($w.ReadyState -ne 4 -or $w.Document.Folder.Self.Path -ne $folder) { continue }
      $there = $true
      if (@($w.Document.SelectedItems()).Count -gt 0) { continue }
      $empty = $true
      $file = $w.Document.Folder.ParseName($name)
      # Picked, and nothing else, in sight and with the focus.
      if ($file) { $w.Document.SelectItem($file, 1 + 4 + 8 + 16) }
    } catch { }
  }
  # Explorer can still be at filling the window, and lets go of it then.
  if ($there -and -not $empty) { $calm++ } else { $calm = 0 }
}`)
}
