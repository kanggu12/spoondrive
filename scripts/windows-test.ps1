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
Check 'one drive runs' (@(Drive).Count -eq 1) (Drive | Out-String)

# How Explorer names it, and that nobody else on this computer reads it.
$self = (New-Object -ComObject Shell.Application).NameSpace('S:\').Self
Check 'Explorer calls it SharePoint' ($self.Name -eq 'SharePoint (S:)') "$($self.Name), $($self.Type)"
Check 'its name in the network leads there too' (Test-Path "\\spoondrive\$env:USERNAME\Finance\Documents\Notes.txt") (Get-PSDrive | Out-String)
$word = 'Sp00n-' + [Guid]::NewGuid().ToString('N')
[void](net.exe user somebody $word /add /y)
$as = [Management.Automation.PSCredential]::new('somebody', (ConvertTo-SecureString $word -AsPlainText -Force))
$there = Join-Path $env:PUBLIC 'somebody'
# The first line shows that the other person can read at all.
$job = "@echo off`r`ntype C:\Windows\win.ini >nul 2>&1 && echo reads > $there.txt`r`ntype \\spoondrive\$env:USERNAME\Finance\Documents\Notes.txt >> $there.txt 2>&1`r`ndir \\spoondrive\$env:USERNAME\Finance >> $there.txt 2>&1`r`n"
[IO.File]::WriteAllText("$there.cmd", $job)
Start-Process cmd.exe "/c $there.cmd" -Credential $as -WorkingDirectory C:\ -Wait -WindowStyle Hidden
$out = if (Test-Path "$there.txt") { Get-Content -Raw "$there.txt" } else { 'it did not run' }
Check 'another person on this computer cannot read it' ($out -match 'reads' -and $out -notmatch 'Friday|Documents') $out

Stop-Process -Force @(Drive)[0].ProcessId
Until 'it is back after it was killed' 20 { Reads }

# One that hangs answers nobody, and the one that watches it starts another.
Add-Type -Namespace Test -Name Native -MemberDefinition '[DllImport("ntdll.dll")] public static extern int NtSuspendProcess(IntPtr process);'
$hung = @(Drive)[0].ProcessId
[void][Test.Native]::NtSuspendProcess((Get-Process -Id $hung).Handle)
Until 'it is back after it hung' 110 { $now = @(Drive); $now.Count -eq 1 -and $now[0].ProcessId -ne $hung -and (Reads) }

# The sign-in ends, and the browser signs in again without a window, as it knows the person.
$out = Run logout; Check 'sign out' ($code -eq 0) $out
$w = [Diagnostics.Stopwatch]::StartNew()
$out = Run login http://127.0.0.1:8900; Check "sign in with a window of the browser, in $([Math]::Round($w.Elapsed.TotalSeconds, 1)) s" ($code -eq 0 -and $out -match 'Minji Kim') $out
$out = Run on finance/doc; Check 'the library is on again' (Reads) $out
$out = Run renew auto; Check 'renew by itself' ($code -eq 0) $out
[void](curl.exe -fsS http://127.0.0.1:8900/fake/signout)
$big = 'S:\Finance\Documents\2026 budget.xlsx'
$w = [Diagnostics.Stopwatch]::StartNew()
$got = try { $f = [IO.File]::OpenRead($big); $n = $f.Read([byte[]]::new(100), 0, 100); $f.Close(); $n } catch { "$_" }
Check "a file that was opened after the sign-in had ended opens, in $([Math]::Round($w.Elapsed.TotalSeconds, 1)) s" ($got -eq 100) "$got`n$(Run log)"
# The file does not wait for the browser to close.
Until 'no browser is left' 10 { -not (Get-CimInstance Win32_Process | Where-Object CommandLine -match 'spoondrive\\browser') }

if ($Update) {
  $before = @(Drive)[0].ProcessId
  & $Update
  Check 'an update brings the drive back' ((Reads) -and @(Drive).Count -eq 1 -and @(Drive)[0].ProcessId -ne $before) (Run log)
  $f = [IO.File]::OpenRead($notes)
  $said = try { & $Update; '' } catch { "$_" }
  $f.Close()
  Check 'an update leaves a drive alone that is in use' ($said -match 'in use' -and (Reads)) $said
}

# What people read when a sign-in has ended and nothing renews it, and when they try to change something.
$out = Run renew off
[void](curl.exe -fsS http://127.0.0.1:8900/fake/signout)
$quarter = 'S:\Finance\Documents\Quarter 3\[draft] plan #2 100%.docx'
$out = cmd.exe /c "type `"$quarter`" >nul" 2>&1 | Out-String
Check "a file after the sign-in has ended: $($out.Trim())" ($out -match 'remote system is not available') $out
$out = cmd.exe /c 'del S:\Finance\Documents\Notes.txt' 2>&1 | Out-String
Check "deleting: $($out.Trim())" ($out -match 'Access is denied' -and (Test-Path $notes)) $out
$out = cmd.exe /c 'copy C:\Windows\win.ini S:\Finance\Documents\' 2>&1 | Out-String
Check "copying there: $($out.Trim())" ($out -match 'Access is denied') $out
$out = curl.exe -sS --unix-socket (Run status --json | ConvertFrom-Json).socket http://localhost/api/status 2>&1 | Out-String
Check 'a program asks through the socket' ($out -match '"signed') $out

# Without a network, what was seen before is there, also after a start.
Stop-Process $sharepoint.Id
$out = Run down; $out += Run up; Check 'it starts without a network' ($code -eq 0) $out
$out = (Get-ChildItem 'S:\Finance\Documents' -ErrorAction SilentlyContinue | Out-String); Check 'the folder that was seen before is there' ($out -match 'Notes\.txt' -and (Reads)) "$out`n$(Run log)"
$sharepoint = Start-Process $Fake 127.0.0.1:8900 -PassThru -WindowStyle Hidden
Start-Sleep 1
$cookie = (curl.exe -fsS http://127.0.0.1:8900/fake/cookie) -join ''
$out = $cookie | & $s login http://127.0.0.1:8900 --stdin 2>&1 | Out-String; Check 'sign in with a code' ($out -match 'Minji Kim') $out

$out = Run off finance/doc; Check 'the library is off' ($code -eq 0 -and -not (Test-Path $notes)) $out
$out = Run on finance/doc; Check 'and on again' (Reads) $out
$f = [IO.File]::OpenRead($notes)
$out = Run down; Check 'a program that uses it is named' ($code -ne 0 -and $out -match 'pwsh|powershell') $out
$f.Close()
Invoke-Expression ((& $s completion powershell) -join "`n")
$typed = 'spoondrive off fin'
$all = ([Management.Automation.CommandCompletion]::CompleteInput($typed, $typed.Length, $null)).CompletionMatches.CompletionText
Check 'Tab completes the name of a library' ($all -contains 'Finance/Documents') "$all"
$out = Run folder T:; Check 'another letter' ($code -eq 0 -and (Test-Path 'T:\Finance\Documents\Notes.txt') -and -not (Test-Path 'S:\')) $out
$out = Run folder S:; Check 'and back' (Reads) $out
$out = Run logout; Check 'sign out at the end' ($code -eq 0) $out
$out = Run down; Check 'down' ($code -eq 0 -and -not (Test-Path 'S:\')) $out
Check 'nothing runs any more' (@(Get-Process spoondrive* -ErrorAction SilentlyContinue).Count -eq 0) (Get-Process spoondrive* -ErrorAction SilentlyContinue | Out-String)
Check 'Windows starts it no more' (-not (Get-ItemProperty 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Run').spoondrive) ''

# Away with it, as "Installed apps" does that, from a drive that is up.
if ($Update) {
  $cookie = (curl.exe -fsS http://127.0.0.1:8900/fake/cookie) -join ''
  $out = $cookie | & $s login http://127.0.0.1:8900 --stdin 2>&1 | Out-String
  $out = Run on finance/doc; Check 'on before it is removed' (Reads) $out
  $entry = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\spoondrive'
  $run = (Get-ItemProperty $entry).UninstallString
  $out = 'no' | cmd.exe /c $run 2>&1 | Out-String
  Check 'it is removed' ($out -match 'is removed') $out
  $left = @(foreach ($p in $Bin, "$env:LOCALAPPDATA\spoondrive", $entry, 'S:\', "$([Environment]::GetFolderPath('Programs'))\spoondrive.lnk", 'HKCU:\Software\Classes\AppUserModelId\spoondrive') { if (Test-Path $p) { $p; Get-ChildItem -Recurse -Force $p -ErrorAction SilentlyContinue | Select-Object -First 20 | ForEach-Object FullName } })
  if ([Environment]::GetEnvironmentVariable('Path', 'User') -match 'spoondrive') { $left += 'Path' }
  if (Get-Process spoondrive* -ErrorAction SilentlyContinue) { $left += 'a process' }
  Check 'nothing is left' ($left.Count -eq 0) ($left -join "`n")
}
Stop-Process $sharepoint.Id
if ($failed) { ''; if (Test-Path $s) { Run log }; throw "$failed failed" }
