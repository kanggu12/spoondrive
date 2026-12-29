# Sign in to SharePoint in a browser window on Windows, for a spoondrive on another computer.
# Nothing is installed. In PowerShell or in a command prompt:
#
#   powershell -c "irm https://raw.githubusercontent.com/kanggu12/spoondrive/main/scripts/signin.ps1 | iex"
#
# A window of Edge or Chrome opens. Once you are signed in, a code is on the clipboard: paste it
# where spoondrive login waits. The window says so and stays until you close it, and this ends with
# it. The password stays in the browser. The code is as good as the password until it runs out.
#
# With more to say to it, the script takes this form, here with the server and without the clipboard:
#
#   powershell -c "& ([scriptblock]::Create((irm URL))) contoso -Print" | ssh server spoondrive login --stdin
#
# It keeps to what the PowerShell 5.1 of Windows can do.
[CmdletBinding()]
param(
    # The SharePoint to sign in to: contoso.sharepoint.com, or contoso for short.
    [string]$Address,
    # The path of the browser to use.
    [string]$Browser,
    # Write the code to a pipe or a file, and not to the clipboard.
    [switch]$Print
)

# In a block of its own, so that nothing stays behind in the PowerShell of whoever runs this.
& {
    $ErrorActionPreference = 'Stop'
    $start = 'https://www.office.com/launch/sharepoint'
    # The steps for every case in which no window can be had.
    $byHand = @'

It works with nothing but your browser, too:

  1. Open {0} and sign in.
  2. Press F12, choose Network, and load the page again.
  3. Right-click the first line of the list, and choose Copy, Copy as cURL (bash).

Paste that where spoondrive login waits.
'@

    # A company can keep PowerShell from using most of .NET, and then nothing below works.
    if ($ExecutionContext.SessionState.LanguageMode -ne 'FullLanguage') {
        Write-Host 'signin: PowerShell may not run scripts like this one on this computer'
        Write-Host ($byHand -f $start)
        return
    }

    # With -Print, what goes through the pipe is the code and nothing else.
    function Tell([string]$text) {
        if ($Print) { [Console]::Error.WriteLine($text) } else { Write-Host $text }
    }
    function Say([string]$what, [string]$text) { Tell ('  {0,-9}  {1}' -f $what, ($text -replace '\p{C}', '')) }

    # The browsers by their programs, with where Windows keeps what a company decided about them.
    $known = @{
        'msedge.exe'  = @('Microsoft Edge', 'Microsoft\Edge')
        'chrome.exe'  = @('Google Chrome', 'Google\Chrome')
        'brave.exe'   = @('Brave', 'BraveSoftware\Brave')
        'vivaldi.exe' = @('Vivaldi', 'Vivaldi')
    }
    function TitleOf([string]$path) {
        $file = [IO.Path]::GetFileName($path)
        if ($known.ContainsKey($file)) { $known[$file][0] } else { $file }
    }

    # Barred says whether a company has turned off what the window needs in a browser.
    function Barred([string]$path) {
        $file = [IO.Path]::GetFileName($path)
        if (-not $known.ContainsKey($file)) { return $false }
        foreach ($root in 'HKLM:', 'HKCU:') {
            $rules = Get-ItemProperty -Path "$root\SOFTWARE\Policies\$($known[$file][1])" -ErrorAction SilentlyContinue
            if ($rules -and $rules.RemoteDebuggingAllowed -eq 0) { return $true }
        }
        return $false
    }

    # Installed lists the browsers that can do this: the default one first, then those that Windows
    # comes with or most people have.
    function Installed {
        $kind = (Get-ItemProperty -Path 'HKCU:\Software\Microsoft\Windows\Shell\Associations\UrlAssociations\https\UserChoice' -ErrorAction SilentlyContinue).ProgId
        $all = @()
        if ($kind) {
            $run = Get-Item -Path "Registry::HKEY_CLASSES_ROOT\$kind\shell\open\command" -ErrorAction SilentlyContinue
            # "C:\...\chrome.exe" --single-argument %1
            if ($run -and $run.GetValue('') -match '^"([^"]+)"|^(\S+)') { $all += @($Matches[1], $Matches[2]) | Where-Object { $_ } }
        }
        foreach ($root in ${env:ProgramFiles(x86)}, $env:ProgramFiles, $env:LOCALAPPDATA) {
            if ($root) { $all += "$root\Microsoft\Edge\Application\msedge.exe", "$root\Google\Chrome\Application\chrome.exe" }
        }
        $all | Where-Object { $known.ContainsKey([IO.Path]::GetFileName($_)) -and (Test-Path -LiteralPath $_) }
    }

    # What the window says at the end. The same page is in signin.sh.
    $page = @'
<!doctype html>
<html lang=en>
<title>You are signed in</title>
<style>
:root { color-scheme: light dark; --back: #f4f2ee; --text: #17181b; --quiet: #62636a; --line: #17181b1f; --ink: #1c1b1a }
@media (prefers-color-scheme: dark) { :root { --back: #111214; --text: #f1ece3; --quiet: #a3a3a8; --line: #f1ece324; --ink: #f1ece3 } }
* { box-sizing: border-box; margin: 0 }
html { height: 100%; background: var(--back) }
body { min-height: 100%; display: grid; place-items: center; padding: 40px 32px; color: var(--text); font: 15px/1.5 'Segoe UI Variable Text', 'Segoe UI', system-ui, sans-serif }
main { width: 100%; max-width: 340px; text-align: center }
svg { width: 104px; display: block; margin: 0 auto 34px; overflow: visible }
h1 { font-size: 30px; font-weight: 600; line-height: 1.15; letter-spacing: -.022em }
#who { margin-top: 12px; overflow-wrap: anywhere }
b { display: block; margin-top: 28px; padding-top: 26px; border-top: 1px solid var(--line); font-weight: 600 }
#next { margin-top: 2px; color: var(--quiet); font-size: 14px }
#who, #next { text-wrap: balance }
</style>
<main>
<svg viewBox='0 -19 91 93'><path fill='var(--ink)' d='M0 3.6C0 1.61 1.61 0 3.6 0H28.16C31.36 0 32.64 1.32 34.88 5.5C37.12 9.68 38.4 11 42.24 11H62.19L56.95 17.78C47.81 29.63 37.78 22.9 27.33 35.35C21.03 42.86 20.67 52.6 26.5 57.5C32.33 62.4 41.87 60.34 48.17 52.84C58.61 40.39 50.25 31.67 60.32 20.61L69.08 11H82.4C84.39 11 86 12.61 86 14.6V70.4C86 72.39 84.39 74 82.4 74H3.6C1.61 74 0 72.39 0 70.4Z'/><path fill='#de8566' d='M62.19 11 83.86 -17.08C85.21 -18.83 87.8 -18.99 89.49 -17.57C91.19 -16.15 91.48 -13.57 89.99 -11.94L69.08 11H62.19Z'/></svg>
<h1>You are signed in</h1><p id=who></p><b>You can close this window</b><p id=next></p>
</main>
'@

    # What the talk with the browser needs to remember.
    $talk = @{ Last = 0; Text = ''; Reading = $null; Decoder = [Text.Encoding]::UTF8.GetDecoder() }
    $buffer = New-Object byte[] 65536
    $letters = New-Object char[] 65537

    # Ask asks the browser something, and returns the result or nothing. Questions and answers end
    # with a zero byte.
    function Ask([string]$method, $params, [string]$session, [int]$seconds = 10) {
        $talk.Last++
        $question = @{ id = $talk.Last; method = $method }
        if ($params) { $question.params = $params }
        if ($session) { $question.sessionId = $session }
        $bytes = [Text.Encoding]::UTF8.GetBytes((ConvertTo-Json $question -Compress -Depth 5) + [char]0)
        try { $to.Write($bytes, 0, $bytes.Length); $to.Flush() } catch { throw 'closed' }
        $until = [DateTime]::UtcNow.AddSeconds($seconds)
        while ([DateTime]::UtcNow -lt $until) {
            $end = $talk.Text.IndexOf([char]0)
            if ($end -ge 0) {
                $one = $talk.Text.Substring(0, $end)
                $talk.Text = $talk.Text.Substring($end + 1)
                # What it tells without being asked has no number.
                if ($one -match ('^\{"id":' + $talk.Last + '[,}]')) { return (ConvertFrom-Json $one).result }
                continue
            }
            if (-not $talk.Reading) { $talk.Reading = $from.ReadAsync($buffer, 0, $buffer.Length) }
            # Short waits, because Ctrl-C has to wait for each of them.
            if (-not $talk.Reading.Wait(250)) { continue }
            $n = $talk.Reading.Result
            $talk.Reading = $null
            if ($n -eq 0) { throw 'closed' }
            $talk.Text += New-Object string($letters, 0, $talk.Decoder.GetChars($buffer, 0, $n, $letters, 0))
        }
    }

    # The page itself asks who is there. It goes the way of the browser, through whatever proxy a
    # company has. The second question is for a person who may not open the first site.
    $who = '(async()=>{for(const q of ["/_api/web/currentuser?$select=Title,Email","/_api/search/query?querytext=%27a%27&rowlimit=1"])' +
        '{const r=await fetch(q,{headers:{Accept:"application/json;odata=nometadata"},redirect:"manual"});if(r.ok){const p=await r.json();' +
        'return [location.origin,[p.Title,p.Email,location.host].filter(x=>x).join(", ")]}}return []})()'

    # SignIn waits until a page of SharePoint is open that knows who is there, and returns the code
    # and the name.
    function SignIn {
        $until = [DateTime]::UtcNow.AddMinutes(10)
        while ([DateTime]::UtcNow -lt $until) {
            $pages = @((Ask 'Target.getTargets').targetInfos | Where-Object { $_.type -eq 'page' })
            # Whoever closes the last window leaves the browser running for a while, without a page.
            if ($pages.Count -eq 0) { throw 'closed' }
            # One without a title has not loaded anything yet. Vivaldi never loads one that is asked before.
            foreach ($one in $pages | Where-Object { $_.title }) {
                $at = $one.url -as [Uri]
                if (-not $at -or -not $at.Host) { continue }
                $origin = $at.GetLeftPart([UriPartial]::Authority)
                if ($want) { if ($origin -ne $want) { continue } }
                # OneDrive and the administration have servers of their own.
                elseif ($at.Host -notlike '*.sharepoint.com' -or $at.Host -match '-(my|admin)\.') { continue }
                $session = (Ask 'Target.attachToTarget' @{ targetId = $one.targetId; flatten = $true }).sessionId
                if (-not $session) { continue }
                $said = (Ask 'Runtime.evaluate' @{ expression = $who; awaitPromise = $true; returnByValue = $true } $session 20).result.value
                $null = Ask 'Target.detachFromTarget' @{ sessionId = $session }
                $talk.Page = $one.targetId
                if (-not $said -or $said[0] -ne $origin) { continue }
                $cookies = (Ask 'Storage.getCookies').cookies
                $fed = $cookies | Where-Object { $_.name -eq 'FedAuth' -and $_.domain.TrimStart('.') -eq $at.Host } | Select-Object -First 1
                # This one counts for all servers of the company, and stands one level up.
                $root = $cookies | Where-Object { $_.name -eq 'rtFa' -and ('.' + $at.Host).EndsWith('.' + $_.domain.TrimStart('.')) } | Select-Object -First 1
                if (-not $fed) { continue }
                $code = "$origin FedAuth=$($fed.value)"
                if ($root) { $code += "; rtFa=$($root.value)" }
                return $code, $said[1]
            }
            Start-Sleep -Milliseconds 500
        }
        throw 'nobody signed in for 10 minutes'
    }

    # Goodbye says in the window that the sign-in is done and what comes next, and waits until the
    # person closes it. The browser would close with this script, and nobody would have read it.
    function Goodbye([string]$name, [string]$next) {
        try {
            # An empty page, so that no address stands above the text.
            $session = (Ask 'Target.attachToTarget' @{ targetId = $talk.Page; flatten = $true }).sessionId
            $null = Ask 'Page.navigate' @{ url = 'about:blank' } $session
            $write = '((page,all)=>{document.open();document.write(page);document.close();for(const id in all)document.getElementById(id).textContent=all[id]})(' +
                (ConvertTo-Json $page) + ',' + (ConvertTo-Json @{ who = $name; next = $next } -Compress) + ')'
            $null = Ask 'Runtime.evaluate' @{ expression = $write } $session
        } catch {
            # Then the page of SharePoint stays.
            $null = $_
        }
        Say 'Window' 'yours to close, and this ends with it'
        # The end of the browser shows as an error. It can have opened another page by itself, and that one is nobody's.
        try { while (-not $running.HasExited) {
            $all = Ask 'Target.getTargets'
            if ($all -and -not @($all.targetInfos | Where-Object { $_.targetId -eq $talk.Page })) { return }
            Start-Sleep -Seconds 1
        } } catch { $null = $_ }
    }

    # ToClipboard puts the code on the clipboard, and keeps it out of the history that Windows has of
    # it and out of the person's other computers. Its name is no command of PowerShell: "copy" is one,
    # and would come first.
    function ToClipboard([string]$code) {
        try {
            Add-Type -AssemblyName System.Windows.Forms
            $data = New-Object Windows.Forms.DataObject
            $data.SetData('UnicodeText', $code)
            $data.SetData('ExcludeClipboardContentFromMonitorProcessing', (New-Object IO.MemoryStream(, [byte[]](1, 0, 0, 0))))
            # Another program can hold the clipboard for a moment.
            [Windows.Forms.Clipboard]::SetDataObject($data, $true, 20, 100)
        } catch {
            Set-Clipboard -Value $code
        }
    }

    $running = $null
    $noWindow = $false
    try {
        $want = ''
        if ($Address) {
            if ($Address -match '@') { throw "$Address is an e-mail address. You type it in the window" }
            $typed = if ($Address -match '://') { $Address } else { "https://$Address" }
            $at = $typed -as [Uri]
            if (-not $at -or -not $at.Host) { throw 'the address names no server' }
            if ($at.Scheme -ne 'https' -and -not $at.IsLoopback) { throw 'the address must start with https://' }
            $want = $at.GetLeftPart([UriPartial]::Authority)
            # The name alone is what people call their SharePoint.
            if ($at.Host -notmatch '[.:]' -and $at.Host -ne 'localhost') { $want += '.sharepoint.com' }
            $start = "$want/_layouts/15/sharepoint.aspx"
        }

        $noWindow = $true
        if (-not $Browser) {
            $all = @(Installed)
            if (-not $all) { throw 'the window needs Edge, Chrome, Brave or Vivaldi, and none of them is installed' }
            $Browser = $all | Where-Object { -not (Barred $_) } | Select-Object -First 1
            if (-not $Browser) { throw "whoever runs this computer has turned off what the window needs in $(TitleOf $all[0])" }
        }
        # Two pipes are the only way in: no port is opened, which any program on this computer could use.
        $to = New-Object IO.Pipes.AnonymousPipeServerStream('Out', 'Inheritable')
        $from = New-Object IO.Pipes.AnonymousPipeServerStream('In', 'Inheritable')
        # Where spoondrive on WSL has it, so that its logout forgets this one too.
        $profiles = Join-Path $env:LOCALAPPDATA (Join-Path 'spoondrive' 'browser')
        $mine = Join-Path $profiles ([IO.Path]::GetFileNameWithoutExtension($Browser))
        # A browser serves its profile to one window at a time, and has this file while it does. Then nobody else can write to it.
        # After a power cut it stays, and means nothing.
        $lock = Join-Path $mine 'lockfile'
        if (Test-Path -LiteralPath $lock) {
            try { [IO.File]::Open($lock, 'Open', 'Write', 'ReadWrite').Close() } catch {
                $noWindow = $false
                throw 'the window of an earlier sign-in is still open. Close it, and run this again'
            }
        }
        $null = New-Item -ItemType Directory -Force $mine
        $null = New-Item -ItemType File -Force (Join-Path $profiles '.spoondrive')
        $how = New-Object Diagnostics.ProcessStartInfo
        $how.FileName = $Browser
        $how.UseShellExecute = $false
        # In a window of an administrator a browser would start itself again without the pipes.
        $how.Arguments = '"--user-data-dir=' + $mine + '" --remote-debugging-pipe --remote-debugging-io-pipes=' +
            $to.GetClientHandleAsString() + ',' + $from.GetClientHandleAsString() +
            ' --do-not-de-elevate --no-first-run --no-default-browser-check --disable-sync --disable-background-mode' +
            ' --disable-features=msEdgeFirstRunExperience --new-window --window-size=560,760 ' + $env:SPOONDRIVE_BROWSER_FLAGS + ' ' + $start
        $running = [Diagnostics.Process]::Start($how)
        # These ends are the browser's now. Without this its end would not be noticed.
        $to.DisposeLocalCopyOfClientHandle()
        $from.DisposeLocalCopyOfClientHandle()
        $answer = $null
        try { $answer = Ask 'Browser.getVersion' $null '' 40 } catch { $answer = $null }
        if (-not $answer) { throw "$(TitleOf $Browser) did not start" }
        $noWindow = $false

        Say 'Window' "opened $(TitleOf $Browser)"
        Say 'Sign-in' 'waiting for you in the window'
        $code, $name = SignIn
        if ($Print) {
            Write-Output $code
            Say 'Handed on' $name
            Goodbye $name 'Then go on in the terminal.'
        } else {
            ToClipboard $code
            Say 'Copied' $name
            Tell 'Next: paste it where spoondrive login waits'
            Goodbye $name 'The code is copied. Paste it where spoondrive login waits.'
        }
    } catch {
        $why = $_.Exception.Message
        if ($why -eq 'closed') { $why = 'the window was closed before the sign-in was done' }
        Tell "signin: $why"
        if ($noWindow) { Tell ($byHand -f $start) }
        # Whatever comes after it in the line must not go on without the code.
        if ($Print) { throw 'signin: nothing was handed on' }
    } finally {
        # Ctrl-C comes by here too.
        if ($running) {
            try { $null = Ask 'Browser.close' $null '' 5 } catch { $null = $_ }
            # It hangs. This is the process that was started here, and no other.
            if (-not $running.WaitForExit(5000)) { $running.Kill() }
        }
    }
}
