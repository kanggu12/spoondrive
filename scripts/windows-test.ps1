# The whole way on Windows, with a fake SharePoint: sign in, a library on a letter, reading, a drive that is killed or
# hangs, and the end. Only for a computer that is thrown away. $Bin has the two programs, $Fake is the fake SharePoint, and
# $Update installs the program once more while the drive is up. $Button presses the button of the extension in a browser.
param([Parameter(Mandatory)][string]$Bin, [Parameter(Mandatory)][string]$Fake, [scriptblock]$Update, [string]$Button)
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
# "reading" is as right as "on": the file was read a moment ago.
$out = Run status; Check 'the status' ($code -eq 0 -and $out -match 'Finance/Documents\s+(on|reading)') $out
$out = Run status --json; Check 'the status for programs' (($out | ConvertFrom-Json).running) $out
$run = (Get-ItemProperty 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Run').spoondrive
Check 'Windows starts it at the sign-in' ($run -match 'spoondrivew\.exe" keep$') $run
Check 'one drive runs' (@(Drive).Count -eq 1) (Drive | Out-String)
# The icon in the taskbar is a program of its own, which comes and goes with the drive.
function Icon { @(Get-CimInstance Win32_Process -Filter "Name='spoondrive.exe'" | Where-Object CommandLine -match '__icon"?$') }
Until 'the icon is in the taskbar' 20 { @(Icon).Count -eq 1 }
# What Task Manager shows as its memory. The other count has the 2 MB that Go sets aside for each thread too, most of which nobody uses.
Start-Sleep 5; $is = Get-CimInstance Win32_PerfFormattedData_PerfProc_Process -Filter "IDProcess=$(@(Icon)[0].ProcessId)"; $own = $is.WorkingSetPrivate / 1MB
Check "it takes $([Math]::Round($own)) MB" ($own -gt 1 -and $own -lt 25) "$own MB, $($is.ThreadCount) threads, $($is.PrivateBytes / 1MB) MB set aside"
foreach ($p in @(Get-CimInstance Win32_Process -Filter "Name like 'spoondrive%'")) { $is = Get-CimInstance Win32_PerfFormattedData_PerfProc_Process -Filter "IDProcess=$($p.ProcessId)"; "        {0,5:n1} MB, {1} threads, {2:n1} MB set aside: {3}" -f ($is.WorkingSetPrivate / 1MB), $is.ThreadCount, ($is.PrivateBytes / 1MB), (($p.CommandLine -split '" ?')[-1]) }
$out = Run tray off; Check 'it can be hidden' ($code -eq 0 -and -not (Icon)) "$out$(Icon | Out-String)"
$out = Run tray on; Until 'and shown again' 10 { @(Icon).Count -eq 1 }
Stop-Process -Force @(Icon)[0].ProcessId
Until 'it is back after it was killed' 30 { @(Icon).Count -eq 1 }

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

# Taken down while it hangs it stays down, and two who start it at the same time both have it.
[void][Test.Native]::NtSuspendProcess((Get-Process -Id @(Drive)[0].ProcessId).Handle)
$out = Run down --now; Check 'one that hangs is taken down' ($code -eq 0) $out
Start-Sleep 6
Check 'and stays down' (-not (Test-Path 'S:\') -and @(Get-Process spoondrive* -ErrorAction SilentlyContinue).Count -eq 0) (Run log)

$out = Run up; $out = Run write on 'finance/documents/quarter 4'; "write on $code"
$bad = 0
foreach ($n in 1..25) {
  "late $n" | Set-Content 'S:\Finance\Documents\Quarter 4\late.txt'
  $out = Run down; if ($code) { $bad++; "  down $code at ${n}: $out" }
  $out = Run up; if ($code -or -not (Reads)) { $bad++; "  up $code at ${n}: $out" }
}
"SAVED 25 times, $bad wrong"
1..([Environment]::ProcessorCount * 2) | ForEach-Object { Start-Process powershell.exe '-NoProfile -Command "while ($true) {}"' -WindowStyle Hidden }; Start-Sleep 3
$w = [Diagnostics.Stopwatch]::StartNew(); $bad = 0
foreach ($n in 1..8) {
  "busy $n" | Set-Content 'S:\Finance\Documents\Quarter 4\late.txt'
  $w.Restart(); $out = Run down; $took = [Math]::Round($w.Elapsed.TotalSeconds, 1); $d = $code
  $w.Restart(); $again = Run up; $u = [Math]::Round($w.Elapsed.TotalSeconds, 1)
  $good = $d -eq 0 -and $code -eq 0 -and (Reads) -and @(Drive).Count -eq 1; if (-not $good) { $bad++ }
  "ROUND $n good ${good}: down $d after $took s, up $code after $u s, $(@(Drive).Count) drives, reads $(Reads)"; if (-not $good) { "  $out $again"; Run log }
}
"BUSY 8 times, $bad wrong"
exit 0


# One that is wanted while the last one still ends. That one has a file to send, and SharePoint takes its time.
$out = Run write on 'finance/documents/quarter 4'; Check 'a folder is open for changes' ($code -eq 0) $out
[void](curl.exe -fsS http://127.0.0.1:8900/fake/slow)
'late' | Set-Content 'S:\Finance\Documents\Quarter 4\late.txt'
$down = Start-Process $s down -PassThru -WindowStyle Hidden -RedirectStandardError "$env:PUBLIC\down.txt"; [void]$down.Handle
$w = [Diagnostics.Stopwatch]::StartNew(); while ((Test-Path 'S:\') -and $w.Elapsed.TotalSeconds -lt 20) { Start-Sleep -Milliseconds 20 }
$ended = $down.HasExited; $out = Run up; $up = $code
[void](curl.exe -fsS http://127.0.0.1:8900/fake/usual)
$down | Wait-Process -Timeout 60
Start-Sleep 8
Check 'it is up when it was wanted while the last one still ended' (-not $ended -and $up -eq 0 -and $down.ExitCode -eq 0 -and @(Drive).Count -eq 1 -and (Reads)) "down was over before: $ended, up $up, down $($down.ExitCode), $(@(Drive).Count) drives, reads $(Reads)`n$out$(Get-Content "$env:PUBLIC\down.txt")`n$(Run log)"
$out = Run write off; Check 'and closed again' ($code -eq 0) $out

# In a terminal of an administrator it says why Explorer would not see the drive, and starts none.
[void](net.exe localgroup administrators somebody /add)
$install = [Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes("`$ProgressPreference = 'SilentlyContinue'; $Update"))
# The same where PowerShell may not compile anything.
$bare = [Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes("`$ProgressPreference = 'SilentlyContinue'; function Add-Type { throw 'not here' }; $Update"))
[IO.File]::WriteAllText("$there-up.cmd", "@echo off`r`ncd /d `"$PWD`"`r`n`"$s`" up > $there-up.txt 2>&1`r`npowershell.exe -NoProfile -ExecutionPolicy Bypass -EncodedCommand $install >> $there-up.txt 2>&1`r`npowershell.exe -NoProfile -ExecutionPolicy Bypass -EncodedCommand $bare > $there-bare.txt 2>&1`r`n")
[IO.File]::WriteAllText("$there.cmd", "@powershell.exe -NoProfile -Command `"Start-Process cmd.exe '/c $there-up.cmd' -Verb RunAs -Wait -WindowStyle Hidden`"`r`n")
Start-Process cmd.exe "/c $there.cmd" -Credential $as -WorkingDirectory C:\ -Wait -WindowStyle Hidden
$out = if (Test-Path "$there-up.txt") { Get-Content -Raw "$there-up.txt" } else { 'it did not run' }
Check 'an administrator is told about Explorer' ($out -match 'this terminal runs as an administrator') $out
if ($Update) { Check 'and installs nothing' ($out -match 'this window runs as an\s+administrator' -and $out -notmatch 'Downloading') $out }
if ($Update) { $out = Get-Content -Raw "$there-bare.txt"; Check 'nor where PowerShell compiles nothing' ($out -match 'this window runs as an\s+administrator' -and $out -notmatch 'Downloading') $out }

# The sign-in ends, and the browser signs in again without a window, as it knows the person.
$out = Run logout; Check 'sign out' ($code -eq 0) $out
$w = [Diagnostics.Stopwatch]::StartNew()
$out = Run login http://127.0.0.1:8900; Check "sign in with a window of the browser, in $([Math]::Round($w.Elapsed.TotalSeconds, 1)) s" ($code -eq 0 -and $out -match 'Minji Kim') $out
# The window is there until the person closes it, or until the browser is needed again.
function Browser { @(Get-CimInstance Win32_Process | Where-Object { $_.CommandLine -match 'spoondrive\\profile' -and $_.CommandLine -notmatch '--type=' }) }
function Holder { @(Get-CimInstance Win32_Process -Filter "Name='spoondrive.exe'" | Where-Object CommandLine -match ' hold ') }
Start-Sleep 1
Check 'the window stays after the sign-in' (@(Browser).Count -eq 1 -and @(Holder).Count -eq 1) "$(Browser | Out-String)$(Holder | Out-String)"
$shut = (Get-Process -Id @(Browser)[0].ProcessId).CloseMainWindow(); Check 'the person closes it' $shut
Until 'nothing is left of it' 10 { -not (Browser) -and -not (Holder) }
$out = Run login http://127.0.0.1:8900; $n = @(Browser).Count; $out += Run logout
Check 'signing out closes it and deletes what it knew' ($n -eq 1 -and $code -eq 0 -and -not (Browser) -and -not (Test-Path "$env:LOCALAPPDATA\spoondrive\profile")) "$n $out"
$out = Run login http://127.0.0.1:8900; Check 'sign in again' ($code -eq 0 -and $out -match 'Minji Kim' -and @(Browser).Count -eq 1) $out
$out = Run on finance/doc; Check 'the library is on again' (Reads) $out
# The button of each browser that is here. It opens windows of Explorer, which would keep the drive in use later.
if ($Button) {
  foreach ($b in "$env:ProgramFiles\Google\Chrome\Application\chrome.exe", "${env:ProgramFiles(x86)}\Microsoft\Edge\Application\msedge.exe") {
    if (-not (Test-Path $b)) { "        not here: $b"; continue }
    $env:SPOONDRIVE_TEST_BUTTON = $b; $env:SPOONDRIVE_TEST_PROGRAM = $s; $env:SPOONDRIVE_TEST_PICTURES = "$PWD"
    $env:SPOONDRIVE_TEST_LINK = 'http://127.0.0.1:8900/sites/finance/Shared%20Documents/Forms/AllItems.aspx?id=%2Fsites%2Ffinance%2FShared%20Documents%2FQuarter%203'
    $out = & { $ErrorActionPreference = 'Continue'; & $Button '-test.v' '-test.timeout' '5m' '-test.run' 'TestButton' 2>&1 | Out-String }; $good = $LASTEXITCODE -eq 0 -and $out -match '--- PASS: TestButton'
    Check "the button in $(Split-Path $b -Leaf)" $good $out
    if ($good) { ($out -split "`n" | Where-Object { $_ -match 'Chrome/|Edg/' }) }
    foreach ($w in @((New-Object -ComObject Shell.Application).Windows())) { if ($w) { $w.Quit() } }
  }
}
# What the menu of Explorer has for something. It is the same list that the window makes.
function Menu([string]$dir, [string]$name) { @((New-Object -ComObject Shell.Application).NameSpace($dir).ParseName($name).Verbs() | ForEach-Object Name) }
$file = Menu 'S:\Finance\Documents' 'Notes.txt'; $dir = Menu 'S:\Finance' 'Documents'; $other = (Menu 'C:\Windows' 'win.ini') + (Menu 'C:\' 'Windows')
Check 'the menu of Explorer has the browser' ($file -contains 'Open in browser' -and $dir -contains 'Open in browser') "file: $file`nfolder: $dir"
Check 'and only on the drive' ($other.Count -gt 0 -and $other -notcontains 'Open in browser') "$other"
# A folder that stays here as a whole, by the same menu. Nobody opens anything in it before there is no network.
$keep = 'Always keep on this computer'; $stop = 'Stop keeping on this computer'; $whole = 'S:\Finance\Documents\Quarter 3'
function Press([string]$entry) { $env:SPOONDRIVE_QUIET_NOTICE = '1'; (New-Object -ComObject Shell.Application).NameSpace((Split-Path $whole)).ParseName((Split-Path $whole -Leaf)).Verbs() | Where-Object Name -eq $entry | ForEach-Object { $_.DoIt() } }
# An empty list is one thing without a name to Windows PowerShell.
function Offline { (@(Run offline --json | ConvertFrom-Json | ForEach-Object { "$($_.path) $($_.state) $($_.files_here)" }) -join ', ').Trim() }
$dir = Menu (Split-Path $whole) 'Quarter 3'; Check 'the menu keeps a folder on this computer' ($dir -contains $keep -and $dir -notcontains $stop -and $file -notcontains $keep) "$dir"
Press $keep; Until 'all of it is here' 30 { (Offline) -eq 'Finance/Documents/Quarter 3 here 1' }
$dir = Menu (Split-Path $whole) 'Quarter 3'; $next = Menu (Split-Path $whole) 'Quarter 4'; Check 'and then it can stop that' ($dir -contains $stop -and $dir -notcontains $keep -and $next -contains $keep -and $next -notcontains $stop) "$dir`n$next"
Press $stop; Until 'it is kept no more' 30 { (Offline) -eq '' }
$out = Run offline on 'Finance/Documents/Quarter 3'; Until 'it is here again' 30 { (Offline) -eq 'Finance/Documents/Quarter 3 here 1' }
$out = Run web --print 'S:\Finance\Documents\Notes.txt'; Check 'the address of a file' ($code -eq 0 -and $out.Trim() -ceq 'http://127.0.0.1:8900/sites/finance/Shared%20Documents/Notes.txt?web=1') $out
$size = [IO.DriveInfo]::new('S'); Check 'the drive does not look full' ($size.AvailableFreeSpace -gt 0 -and $size.TotalSize -gt 0) "$($size.AvailableFreeSpace) of $($size.TotalSize)"
$out = Run renew auto; Check 'renew by itself' ($code -eq 0) $out
[void](curl.exe -fsS http://127.0.0.1:8900/fake/signout)
$big = 'S:\Finance\Documents\2026 budget.xlsx'
$w = [Diagnostics.Stopwatch]::StartNew()
$got = try { $f = [IO.File]::OpenRead($big); $n = $f.Read([byte[]]::new(100), 0, 100); $f.Close(); $n } catch { "$_" }
Check "a file that was opened after the sign-in had ended opens, in $([Math]::Round($w.Elapsed.TotalSeconds, 1)) s" ($got -eq 100) "$got`n$(Run log)"
# The file does not wait for the browser to close. One that does not answer is ended after 5 seconds, and what it has started ends after it.
function Left { Get-CimInstance Win32_Process | Where-Object CommandLine -match 'spoondrive\\profile' }
Until 'no browser is left' 30 { -not (Left) }
Left | ForEach-Object { "        still there: $($_.ProcessId) of $($_.ParentProcessId) since $($_.CreationDate): $($_.CommandLine)" }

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
# In Windows PowerShell, what a command writes to the other output would end this.
function Cmd([string]$line) { $ErrorActionPreference = 'Continue'; cmd.exe /c $line 2>&1 | Out-String }
$out = Run renew off
[void](curl.exe -fsS http://127.0.0.1:8900/fake/signout)
# Most of this one has never been read, and the folder that is kept here is another one.
$out = Cmd "type `"$big`" >nul"
Check "a file after the sign-in has ended: $($out.Trim())" ($out -match 'remote system is not available') $out
$out = Cmd 'del S:\Finance\Documents\Notes.txt'
Check "deleting: $($out.Trim())" ($out -match 'Access is denied' -and (Test-Path $notes)) $out
$out = Cmd 'copy C:\Windows\win.ini S:\Finance\Documents\'
Check "copying there: $($out.Trim())" ($out -match 'Access is denied') $out
$out = curl.exe -sS --unix-socket (Run status --json | ConvertFrom-Json).socket http://localhost/api/status 2>&1 | Out-String
Check 'a program asks through the socket' ($out -match '"signed') $out

# Without a network, what was seen before is there, also after a start.
Stop-Process $sharepoint.Id
$out = Run down; $out += Run up; Check 'it starts without a network' ($code -eq 0) $out
$out = (Get-ChildItem 'S:\Finance\Documents' -ErrorAction SilentlyContinue | Out-String); Check 'the folder that was seen before is there' ($out -match 'Notes\.txt' -and (Reads)) "$out`n$(Run log)"
$sizes = @(Get-ChildItem $whole -ErrorAction SilentlyContinue | ForEach-Object { try { [IO.File]::ReadAllBytes($_.FullName).Length } catch { "$_" } } | Sort-Object) -join ' '
Check 'a folder that is kept here opens without one' ($sizes -eq "$((3 -shl 20) + 17)") "$sizes`n$(Run offline)"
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
# What the menu of Explorer has started shows its notification for 20 seconds.
Get-CimInstance Win32_Process -Filter "Name LIKE 'spoondrive%'" | ForEach-Object { "        still there: $($_.ProcessId) of $($_.ParentProcessId) since $($_.CreationDate): $($_.CommandLine)" }
Until 'nothing runs any more' 25 { @(Get-Process spoondrive* -ErrorAction SilentlyContinue).Count -eq 0 }
Check 'Windows starts it no more' (-not (Get-ItemProperty 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Run').spoondrive) ''

# Away with it, as "Installed apps" does that, from a drive that is up.
if ($Update) {
  $cookie = (curl.exe -fsS http://127.0.0.1:8900/fake/cookie) -join ''
  $out = $cookie | & $s login http://127.0.0.1:8900 --stdin 2>&1 | Out-String
  $out = Run on finance/doc; Check 'on before it is removed' (Reads) $out
  $hosts = 'Google\Chrome', 'Microsoft\Edge', 'Chromium' | ForEach-Object { "HKCU:\Software\$_\NativeMessagingHosts\io.github.kanggu12.spoondrive" }
  $out = Run extension --json; Check 'the browsers know it before' (@($hosts | Where-Object { Test-Path $_ }).Count -eq 3) $out
  $entry = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\spoondrive'
  $run = (Get-ItemProperty $entry).UninstallString
  # An agent that has it running does not keep it on the computer.
  $agent = New-Object Diagnostics.ProcessStartInfo $s, 'mcp'
  $agent.UseShellExecute = $false; $agent.RedirectStandardInput = $true; $agent.RedirectStandardOutput = $true
  $agent = [Diagnostics.Process]::Start($agent)
  $out = & { $ErrorActionPreference = 'Continue'; 'no' | cmd.exe /c $run 2>&1 | Out-String }
  Check 'it is removed' ($out -match 'is removed') $out
  $left = @(foreach ($p in $hosts + $Bin, "$env:LOCALAPPDATA\spoondrive", $entry, 'S:\', "$([Environment]::GetFolderPath('Programs'))\spoondrive.lnk", 'HKCU:\Software\Classes\AppUserModelId\spoondrive', 'HKCU:\Software\Classes\Directory\shell\spoondrive', 'HKCU:\Software\Classes\Directory\shell\spoondrive.keep', 'HKCU:\Software\Classes\Directory\shell\spoondrive.stop') { if (Test-Path $p) { $p; Get-ChildItem -Recurse -Force $p -ErrorAction SilentlyContinue | Select-Object -First 20 | ForEach-Object FullName } })
  if ([Environment]::GetEnvironmentVariable('Path', 'User') -match 'spoondrive') { $left += 'Path' }
  # In a path the star would mean all of them.
  if (Test-Path -LiteralPath 'HKCU:\Software\Classes\*\shell\spoondrive') { $left += 'the menu of files' }
  if (Get-Process spoondrive* -ErrorAction SilentlyContinue) { $left += 'a process' }
  $left += @(Get-ChildItem $env:TEMP -Filter 'spoondrive*' | ForEach-Object FullName)
  Check 'nothing is left' ($left.Count -eq 0) ($left -join "`n")
}
Stop-Process $sharepoint.Id
if ($failed) { ''; if (Test-Path $s) { Run log }; throw "$failed failed" }
