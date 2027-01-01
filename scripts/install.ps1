# Install spoondrive on Windows from a GitHub release, for this user, and go on with the sign-in. Each release carries this
# script with its own version written in (Windows PowerShell 5.1 or PowerShell 7):
#
#   irm https://github.com/kanggu12/spoondrive/releases/download/vX.Y.Z/spoondrive-X.Y.Z-windows-installer.ps1 | iex
#
# The drive gets its letter from WinFsp, a driver that the archive carries. Where it is missing, Windows asks once whether it
# may be installed. Run this again to update: the drive that is up comes back with the new version.
#
# Settings, all optional, as environment variables:
#   SPOONDRIVE_VERSION   release to install (default: the one this script came with; this copy in the repository installs the
#                        latest)
#   SPOONDRIVE_BIN_DIR   where the program goes (default: where it is, or else %LOCALAPPDATA%\Programs\spoondrive)
#   SPOONDRIVE_BASE_URL  where releases are downloaded from (mirrors, tests)
#   SPOONDRIVE_SETUP     "no" ends after the installation, and does not go on with the sign-in
# Only .NET and core commands: a Windows PowerShell that another shell has started may find the modules of PowerShell 7.
& {
  $ErrorActionPreference = 'Stop'
  # An old .NET does not offer by itself what GitHub asks for.
  [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
  # The drives of an administrator and those of the desktop do not see each other, and Explorer would not show this one.
  $kind = 0; $n = 0
  $me = [Security.Principal.WindowsIdentity]::GetCurrent()
  try {
    Add-Type -Namespace Spoondrive -Name Token -MemberDefinition '[DllImport("advapi32.dll")] public static extern bool GetTokenInformation(IntPtr token, int what, out int value, int size, out int needed);'
    [void][Spoondrive.Token]::GetTokenInformation($me.Token, 18, [ref]$kind, 4, [ref]$n)
  } catch { }
  if ($kind -eq 0 -and ([Security.Principal.WindowsPrincipal]$me).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    # Not every computer lets PowerShell compile that. Without UAC, and for the account that Windows itself made, there is
    # only one kind of window.
    $split = [Microsoft.Win32.Registry]::GetValue('HKEY_LOCAL_MACHINE\SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System', 'EnableLUA', 1)
    if ($split -ne 0 -and -not $me.User.IsWellKnown([Security.Principal.WellKnownSidType]::AccountAdministratorSid)) { $kind = 2 }
  }
  if ($me.IsSystem) { throw 'spoondrive install: it installs for one person, and this is the account of Windows itself. Run it as the person who will use the drive' }
  if ($kind -eq 2) { throw 'spoondrive install: this window runs as an administrator, and nothing was installed. Run the same line in an ordinary PowerShell window' }
  $repo = 'kanggu12/spoondrive'
  # Where somebody looks at it, the lines stand where those of the program do, and what is done has a mark. This file is
  # plain ASCII, because an old PowerShell takes any other letter apart when it downloads it.
  $seen = -not [Console]::IsOutputRedirected
  $in = if ($seen) { '  ' } else { '' }
  $did = {
    param($text)
    if ($seen) { Write-Host "  $([char]$(if ($env:WT_SESSION) { 0x2713 } else { 0x221A })) " -ForegroundColor Green -NoNewline }
    Write-Host $text
  }
  # The release this script installs, written in by scripts/installers.sh.
  $release = ''
  $web = New-Object Net.WebClient
  $web.Headers['User-Agent'] = 'installer'
  if ($web.Proxy) { $web.Proxy.Credentials = [Net.CredentialCache]::DefaultNetworkCredentials }
  $get = {
    param($from, $to)
    try { if ($to) { $web.DownloadFile($from, $to) } else { $web.DownloadString($from) } }
    catch { throw "spoondrive install: could not download ${from}: $($_.Exception.GetBaseException().Message)" }
  }
  $version = if ($env:SPOONDRIVE_VERSION) { $env:SPOONDRIVE_VERSION } else { $release }
  if (-not $version) {
    # The page of the latest release leads to its tag.
    $ask = [Net.WebRequest]::Create("https://github.com/$repo/releases/latest")
    $ask.Method = 'HEAD'
    $answer = $ask.GetResponse()
    $version = ($answer.ResponseUri.AbsolutePath -split '/')[-1]
    $answer.Close()
  }
  $version = "$version" -replace '^v', ''
  if ($version -notmatch '^[0-9]') { throw 'spoondrive install: no release found' }
  if ([Environment]::OSVersion.Version.Build -lt 17134) { throw 'spoondrive install: it needs Windows 10 version 1803 or newer' }

  # What the computer is, and not what this PowerShell was built for.
  $machine = [Microsoft.Win32.Registry]::GetValue('HKEY_LOCAL_MACHINE\SYSTEM\CurrentControlSet\Control\Session Manager\Environment', 'PROCESSOR_ARCHITECTURE', '')
  $arch = switch ($machine) { 'AMD64' { 'x64' } 'ARM64' { 'arm64' } default { throw "spoondrive install: there is no release for $machine" } }
  $base = if ($env:SPOONDRIVE_BASE_URL) { $env:SPOONDRIVE_BASE_URL } else { "https://github.com/$repo/releases/download" }
  $name = "spoondrive-$version-windows-$arch"
  # An update goes where the program is.
  $has = [string][Microsoft.Win32.Registry]::GetValue('HKEY_CURRENT_USER\Software\Microsoft\Windows\CurrentVersion\Uninstall\spoondrive', 'InstallLocation', '')
  if ($has -and -not [IO.File]::Exists([IO.Path]::Combine($has, 'spoondrive.exe'))) { $has = '' }
  $dir = if ($env:SPOONDRIVE_BIN_DIR) { $env:SPOONDRIVE_BIN_DIR } elseif ($has) { $has } else { Join-Path $env:LOCALAPPDATA 'Programs\spoondrive' }
  # .NET knows nothing of the folder of this window.
  $dir = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($dir).TrimEnd('\')
  # The first one would stay, and come first in Path.
  if ($has -and $has -ne $dir) { throw "spoondrive install: it is installed in $has, and nothing was changed. Remove it in the settings of Windows first, or leave SPOONDRIVE_BIN_DIR out" }
  $exe = Join-Path $dir 'spoondrive.exe'
  $programs = 'spoondrive.exe', 'spoondrivew.exe'
  $work = Join-Path ([IO.Path]::GetTempPath()) "spoondrive-install-$([Guid]::NewGuid().ToString('N'))"
  $up = $false; $file = $null; $held = $null
  # Windows renames the file of a program that runs, but does not replace it. What earlier runs left goes when it can.
  $sweep = { foreach ($f in [IO.Directory]::GetFiles($dir, 'spoondrive*')) { if ($f -match '\\spoondrivew?\.exe\.\d+\.(old|new)$') { try { [IO.File]::Delete($f) } catch { } } } }
  # Runs the program and gives what it says. In Windows PowerShell a word on the other output would be an error.
  $run = { param($words) $ErrorActionPreference = 'Continue'; & $exe @words 2>&1 | ForEach-Object { "$_" } }
  try {
    Write-Host "${in}Downloading $name.zip"
    [void][IO.Directory]::CreateDirectory($work)
    $zip = Join-Path $work "$name.zip"
    & $get "$base/v$version/$name.zip" $zip
    $sums = & $get "$base/v$version/spoondrive-$version-checksums.txt"
    # Refuse a download whose checksum does not match the release's list.
    $want = ($sums -split "`n" | Where-Object { $_ -match " $([regex]::Escape("$name.zip"))\s*$" }) -split ' ' | Select-Object -First 1
    $sum = { param($of) $sha = [Security.Cryptography.SHA256]::Create(); try { -join ($sha.ComputeHash($of) | ForEach-Object { $_.ToString('x2') }) } finally { $sha.Dispose() } }
    # Nobody can write to it as long as it is open here.
    $file = [IO.File]::OpenRead($zip)
    $have = & $sum $file
    if (-not $want -or $have -ne $want) { throw "spoondrive install: checksum mismatch for $name.zip" }
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    [IO.Compression.ZipFile]::ExtractToDirectory($zip, $work)
    $from = Join-Path $work $name

    # The driver. Windows asks for it in a window of its own. One before 2.0 that another program has brought gets the new
    # version: the old ones let a file look deleted that is still there.
    $fsp = [Microsoft.Win32.RegistryKey]::OpenBaseKey('LocalMachine', 'Registry32').OpenSubKey('SOFTWARE\WinFsp')
    $dll = if ($fsp -and $fsp.GetValue('InstallDir')) { Join-Path $fsp.GetValue('InstallDir') "bin\winfsp-$(if ($arch -eq 'arm64') { 'a64' } else { 'x64' }).dll" }
    if (-not $dll -or -not [IO.File]::Exists($dll) -or [Diagnostics.FileVersionInfo]::GetVersionInfo($dll).FileMajorPart -lt 2) {
      Write-Host "${in}Installing WinFsp, the driver that gives the drive its letter. Windows asks you to allow it."
      $msi = Get-ChildItem -LiteralPath $from -Filter 'winfsp-*.msi' | Select-Object -First 1
      # What an administrator is about to run stays what it was in the download: nobody can write to it either.
      $held = [IO.File]::OpenRead($msi.FullName)
      $pack = [IO.Compression.ZipFile]::OpenRead($zip)
      try { $same = (& $sum $held) -eq (& $sum (($pack.Entries | Where-Object Name -eq $msi.Name).Open())) } finally { $pack.Dispose() }
      if (-not $same) { throw 'spoondrive install: another program has changed the installer of WinFsp, and nothing was installed' }
      try { $p = Start-Process msiexec.exe -ArgumentList "/i `"$($msi.FullName)`" /qn /norestart" -Verb RunAs -Wait -PassThru }
      catch { throw 'spoondrive install: Windows was not allowed to install WinFsp, and nothing was installed. Run this again and choose Yes' }
      if ($p.ExitCode -notin 0, 3010) { throw "spoondrive install: the installation of WinFsp failed with $($p.ExitCode), and nothing was installed" }
    }

    [void][IO.Directory]::CreateDirectory($dir)
    & $sweep
    # The new ones are there before anything ends, so that only their names are left to change.
    $ready = @{}
    foreach ($p in $programs) {
      $ready[$p] = Join-Path $dir "$p.$([DateTime]::Now.Ticks).new"
      [IO.File]::Copy((Join-Path $from $p), $ready[$p])
    }
    # A drive that is up ends with the old program and comes back with the new one. While a program has a file open there,
    # it stays up and nothing changes.
    if ([IO.File]::Exists($exe)) {
      $said = & $run @('status', '--json')
      $up = "$said" -match '"running":\s*true'
      if ($up) {
        $said = & $run @('down')
        if ($LASTEXITCODE -ne 0) { $up = $false; & $sweep; throw "spoondrive install: the drive is in use, and nothing was changed`n$($said -join "`n")" }
      }
    }
    $moved = @()
    try {
      foreach ($p in $programs) {
        $to = Join-Path $dir $p
        if ([IO.File]::Exists($to)) {
          $old = "$to.$([DateTime]::Now.Ticks).old"
          [IO.File]::Move($to, $old)
          $moved += , @($old, $to)
        }
        [IO.File]::Move($ready[$p], $to)
      }
    } catch {
      # Then the old ones go on.
      foreach ($m in $moved) { [IO.File]::Delete($m[1]); [IO.File]::Move($m[0], $m[1]) }
      throw
    }
    # Under names of their own: the folder can be one with other programs in it.
    foreach ($f in @('LICENSE', 'spoondrive-LICENSE.txt'), @('THIRD_PARTY_NOTICES.md', 'spoondrive-THIRD_PARTY_NOTICES.md'), @('WinFsp-License.txt', 'spoondrive-WinFsp-License.txt'), @('uninstall.ps1', 'spoondrive-uninstall.ps1')) {
      [IO.File]::Copy((Join-Path $from $f[0]), (Join-Path $dir $f[1]), $true)
    }
    & $sweep
  } finally {
    $web.Dispose()
    foreach ($f in $file, $held) { if ($f) { $f.Dispose() } }
    if ($up) { [void](& $run @('up')) }
    # What looks for viruses may still read in there, and Windows cleans that folder up itself.
    try { [IO.Directory]::Delete($work, $true) } catch { }
  }

  # For this window and for those to come.
  if (($env:Path -split ';') -notcontains $dir) { $env:Path = "$env:Path;$dir" }
  # Read from the registry itself, as Windows writes %USERPROFILE% and its like there, and these have to stay.
  $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true)
  if ($key) {
    $path = [string]$key.GetValue('Path', '', 'DoNotExpandEnvironmentNames')
    if (($path -split ';') -notcontains $dir) {
      $key.SetValue('Path', (@($path.TrimEnd(';'), $dir) | Where-Object { $_ }) -join ';', 'ExpandString')
      # Setting any variable this way tells the running programs that the environment has changed.
      [Environment]::SetEnvironmentVariable('SPOONDRIVE_PATH', $null, 'User')
    }
    $key.Dispose()
  }
  # The entry in "Installed apps".
  $key = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey('Software\Microsoft\Windows\CurrentVersion\Uninstall\spoondrive')
  $shell = Join-Path $env:windir 'System32\WindowsPowerShell\v1.0\powershell.exe'
  $remove = Join-Path $dir 'spoondrive-uninstall.ps1'
  foreach ($e in @(
      @('DisplayName', 'spoondrive'), @('DisplayVersion', $version), @('DisplayIcon', $exe), @('Publisher', 'J.-G. Kang'),
      @('InstallLocation', $dir), @('URLInfoAbout', "https://github.com/$repo"),
      @('UninstallString', "`"$shell`" -NoProfile -Command `"Invoke-Expression (Get-Content -Raw -LiteralPath '$($remove -replace "'", "''")')`""))) {
    $key.SetValue($e[0], $e[1])
  }
  $key.SetValue('NoModify', 1); $key.SetValue('NoRepair', 1)
  $size = (([IO.DirectoryInfo]$dir).GetFiles() | Measure-Object Length -Sum).Sum
  $key.SetValue('EstimatedSize', [int]($size / 1KB))
  $key.Dispose()
  # The entry in the Start menu. The drive works without, where the policy of a company or a name in letters that this part of
  # Windows does not know is in the way.
  try {
    $link = (New-Object -ComObject WScript.Shell).CreateShortcut((Join-Path ([Environment]::GetFolderPath('Programs')) 'spoondrive.lnk'))
    $link.TargetPath = $exe
    $link.WorkingDirectory = $env:USERPROFILE
    $link.Description = 'SharePoint as a drive'
    $link.Save()
  } catch { }
  & $did "Installed $exe, version $version"
  # Where nobody looks, as in a script, it is only installed.
  if ($env:SPOONDRIVE_SETUP -eq 'no' -or [Console]::IsOutputRedirected -or [Console]::IsInputRedirected) { Write-Host "`nNext: spoondrive"; return }
  Write-Host ''
  & $exe
}
