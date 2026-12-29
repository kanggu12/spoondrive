# Installs with the setup file and with the script, removes the program in between, and compares what the two leave behind.
# Only for a computer that is thrown away. The script downloads from SPOONDRIVE_BASE_URL, which this serves from the folder it
# is in.
param([Parameter(Mandatory)][string]$Setup, [Parameter(Mandatory)][string]$Script)
$ErrorActionPreference = 'Stop'
if (-not $env:SPOONDRIVE_THROWAWAY) { throw 'this runs only on a computer that is thrown away' }
$dir = "$env:LOCALAPPDATA\Programs\spoondrive"
$entry = 'Software\Microsoft\Windows\CurrentVersion\Uninstall\spoondrive'
function Remove {
  $run = (Get-ItemProperty "HKCU:\$entry").UninstallString
  $ErrorActionPreference = 'Continue'
  $said = 'no' | cmd.exe /c $run 2>&1 | Out-String
  if ($said -notmatch 'is removed') { throw "it was not removed: $said" }
}
function State {
  Get-ChildItem $dir | Sort-Object Name | ForEach-Object { "file $($_.Name) $((Get-FileHash $_.FullName).Hash)" }
  foreach ($at in $entry, 'Environment') {
    $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey($at)
    foreach ($name in $key.GetValueNames() | Sort-Object) {
      if ($at -eq 'Environment' -and $name -ne 'Path') { continue }
      "value $name $($key.GetValueKind($name)) $($key.GetValue($name, '', 'DoNotExpandEnvironmentNames'))"
    }
  }
  $link = (New-Object -ComObject WScript.Shell).CreateShortcut("$([Environment]::GetFolderPath('Programs'))\spoondrive.lnk")
  "link $($link.TargetPath), $($link.Arguments), $($link.WorkingDirectory), $($link.Description)"
}
if (Test-Path "HKCU:\$entry") { Remove }
$path = [Environment]::GetEnvironmentVariable('Path', 'User')
$said = & $Setup --quiet | Out-String
if ($LASTEXITCODE) { throw "the setup file: $said" }
$one = @(State)
Remove
if ([Environment]::GetEnvironmentVariable('Path', 'User') -ne $path) { throw 'Path is not what it was' }
$server = Start-Process python "-m http.server 8901 --bind 127.0.0.1 --directory `"$(Split-Path $Script)`"" -PassThru -WindowStyle Hidden
Start-Sleep 3
try { Invoke-Expression (Get-Content -Raw $Script) } finally { Stop-Process $server.Id }
$two = @(State)
Remove
$one
$other = @(Compare-Object $one $two)
if ($other -or $one.Count -lt 15) { $other | Format-Table -Wrap -AutoSize | Out-String; throw 'the two do not leave the same behind' }
"ok      the setup file and the script leave the same $($one.Count) things behind"

# An update goes where the program is, with either of them.
$dir = "$env:LOCALAPPDATA\some 'odd' folder [1]"
$said = & $Setup --quiet --folder $dir | Out-String
if ($LASTEXITCODE -or -not (Test-Path -LiteralPath "$dir\spoondrive.exe")) { throw "another folder: $said" }
$said = & $Setup --quiet | Out-String
if ($said -notmatch 'is installed already') { throw "the setup file does not find it there: $said" }
$server = Start-Process python "-m http.server 8901 --bind 127.0.0.1 --directory `"$(Split-Path $Script)`"" -PassThru -WindowStyle Hidden
Start-Sleep 3
try {
  Invoke-Expression (Get-Content -Raw $Script)
  # Neither puts a second one beside it.
  $env:SPOONDRIVE_BIN_DIR = "$env:LOCALAPPDATA\another"
  $said = try { Invoke-Expression (Get-Content -Raw $Script); '' } catch { "$_" }
  if ($said -notmatch 'it is installed in') { throw "the script puts a second one into another folder: $said" }
} finally { $env:SPOONDRIVE_BIN_DIR = ''; Stop-Process $server.Id }
$said = & { $ErrorActionPreference = 'Continue'; & $Setup --quiet --folder "$env:LOCALAPPDATA\another" 2>&1 | Out-String }
if (-not $LASTEXITCODE -or $said -notmatch 'is installed in' -or (Test-Path "$env:LOCALAPPDATA\another")) { throw "the setup file puts a second one into another folder: $said" }
if ((Get-ItemProperty "HKCU:\$entry").InstallLocation -ne $dir -or (Test-Path "$env:LOCALAPPDATA\Programs\spoondrive")) { throw 'the script did not go where the program is' }
Remove
if (Test-Path -LiteralPath $dir) { throw 'its folder is still there' }
'ok      both update the program where it is'
$global:LASTEXITCODE = 0
