# The whole way on Windows, with a fake SharePoint: sign in, a library on a letter, reading, a drive that is killed or
# hangs, and the end. Only for a computer that is thrown away. $Bin has the two programs, $Fake is the fake SharePoint, and
# $Update installs the program once more while the drive is up.
param([Parameter(Mandatory)][string]$Bin, [Parameter(Mandatory)][string]$Fake, [scriptblock]$Update)
$ErrorActionPreference = 'Stop'
if (-not $env:SPOONDRIVE_THROWAWAY) { throw 'this runs only on a computer that is thrown away' }
$s = Join-Path $Bin 'spoondrive.exe'
$failed = 0
function Check([string]$what, [bool]$good, $said) {
  if ($good) { "ok      $what" } else { "FAILED  $what"; "$said" -split "`n" | ForEach-Object { "          $_" }; $script:failed++ }
}
# Its messages for people come on the other output, which is no failure.
function Run { $ErrorActionPreference = 'Continue'; $out = & $s @args 2>&1 | Out-String; $script:code = $LASTEXITCODE; $out }
function Until([string]$what, [int]$seconds, [scriptblock]$is) {
  $w = [Diagnostics.Stopwatch]::StartNew()
  while ($w.Elapsed.TotalSeconds -lt $seconds) { if (& $is) { "ok      $what, after $([Math]::Round($w.Elapsed.TotalSeconds, 1)) s"; return }; Start-Sleep -Milliseconds 100 }
  Check "$what in $seconds s" $false (Run log)
}
$sharepoint = Start-Process $Fake 127.0.0.1:8900 -PassThru -WindowStyle Hidden
Start-Sleep 1
$notes = 'S:\Finance\Documents\Notes.txt'
function Reads { try { (Get-Content -Raw $notes -ErrorAction Stop) -match 'Friday' } catch { $false } }
function Drive { $ErrorActionPreference = 'Continue'; @(Get-CimInstance Win32_Process -Filter "Name like 'spoondrive%'" | Where-Object CommandLine -match 'serve"?$') }

$out = Run version; Check 'the version names WinFsp' ($code -eq 0 -and $out -match 'Bill Zissimopoulos') $out
$out = Run doctor; Check 'the doctor finds WinFsp' ($out -match 'ok\s+WinFsp') $out
$cookie = (curl.exe -fsS http://127.0.0.1:8900/fake/cookie) -join ''
$out = $cookie | & $s login http://127.0.0.1:8900 --stdin 2>&1 | Out-String; Check 'sign in' ($out -match 'Minji Kim') $out
$out = Run on finance/doc; Check 'a library is on' ($code -eq 0 -and $out -match 'is on') $out
Check 'its file can be read' (Reads) (Run log)
$out = Run status; Check 'the status' ($code -eq 0 -and $out -match 'Finance/Documents\s+on') $out
$out = Run status --json; Check 'the status for programs' (($out | ConvertFrom-Json).running) $out
$run = (Get-ItemProperty 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Run').spoondrive
Check 'Windows starts it at the sign-in' ($run -match 'spoondrivew\.exe" keep$') $run
Check 'one drive runs' ((Drive).Count -eq 1) (Drive | Out-String)

Stop-Process -Force (Drive)[0].ProcessId
Until 'it is back after it was killed' 20 { Reads }

if ($Update) {
  $before = (Drive)[0].ProcessId
  & $Update
  Check 'an update brings the drive back' ((Reads) -and (Drive).Count -eq 1 -and (Drive)[0].ProcessId -ne $before) (Run log)
  $f = [IO.File]::OpenRead($notes)
  $said = try { & $Update; '' } catch { "$_" }
  $f.Close()
  Check 'an update leaves a drive alone that is in use' ($said -match 'in use' -and (Reads)) $said
}

$out = Run off finance/doc; Check 'the library is off' ($code -eq 0 -and -not (Test-Path $notes)) $out
$out = Run on finance/doc; Check 'and on again' (Reads) $out
$f = [IO.File]::OpenRead($notes)
$out = Run down; Check 'a program that uses it is named' ($code -ne 0 -and $out -match 'pwsh|powershell') $out
$f.Close()
$out = Run folder T:; Check 'another letter' ($code -eq 0 -and (Test-Path 'T:\Finance\Documents\Notes.txt') -and -not (Test-Path 'S:\')) $out
$out = Run folder S:; Check 'and back' (Reads) $out
$out = Run logout; Check 'sign out' ($code -eq 0) $out
$out = Run down; Check 'down' ($code -eq 0 -and -not (Test-Path 'S:\')) $out
Check 'nothing runs any more' (@(Get-Process spoondrive* -ErrorAction SilentlyContinue).Count -eq 0) (Get-Process spoondrive* -ErrorAction SilentlyContinue | Out-String)
Check 'Windows starts it no more' (-not (Get-ItemProperty 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Run').spoondrive) ''
Stop-Process $sharepoint.Id
if ($failed) { ''; Run log; throw "$failed failed" }
