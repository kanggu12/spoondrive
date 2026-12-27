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
#   SPOONDRIVE_BIN_DIR   where the program goes (default: %LOCALAPPDATA%\Programs\spoondrive)
#   SPOONDRIVE_BASE_URL  where releases are downloaded from (mirrors, tests)
#   SPOONDRIVE_SETUP     "no" ends after the installation, and does not go on with the sign-in
# Only .NET and core commands: a Windows PowerShell that another shell has started may find the modules of PowerShell 7.
& {
  $ErrorActionPreference = 'Stop'
  # An old .NET does not offer by itself what GitHub asks for.
  [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
  $repo = 'kanggu12/spoondrive'
  # The release this script installs, written in by scripts/installers.sh.
  $release = ''
  $web = New-Object Net.WebClient
  $web.Headers['User-Agent'] = 'installer'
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
  $dir = if ($env:SPOONDRIVE_BIN_DIR) { $env:SPOONDRIVE_BIN_DIR } else { Join-Path $env:LOCALAPPDATA 'Programs\spoondrive' }
  # .NET knows nothing of the folder of this window.
  $dir = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($dir)
  $exe = Join-Path $dir 'spoondrive.exe'
  $programs = 'spoondrive.exe', 'spoondrivew.exe'
  $work = Join-Path ([IO.Path]::GetTempPath()) "spoondrive-install-$PID"
  $up = $false
  # Windows renames the file of a program that runs, but does not replace it. What earlier runs left goes when it can.
  $sweep = { foreach ($f in [IO.Directory]::GetFiles($dir, 'spoondrive*.old')) { try { [IO.File]::Delete($f) } catch { } } }
  # Runs the program and gives what it says. In Windows PowerShell a word on the other output would be an error.
  $run = { param($words) $ErrorActionPreference = 'Continue'; & $exe @words 2>&1 | ForEach-Object { "$_" } }
  try {
    Write-Host "Downloading $name.zip"
    [void][IO.Directory]::CreateDirectory($work)
    $zip = Join-Path $work "$name.zip"
    & $get "$base/v$version/$name.zip" $zip
    $sums = & $get "$base/v$version/spoondrive-$version-checksums.txt"
    # Refuse a download whose checksum does not match the release's list.
    $want = ($sums -split "`n" | Where-Object { $_ -match " $([regex]::Escape("$name.zip"))\s*$" }) -split ' ' | Select-Object -First 1
    $sha = [Security.Cryptography.SHA256]::Create()
    $file = [IO.File]::OpenRead($zip)
    try { $have = -join ($sha.ComputeHash($file) | ForEach-Object { $_.ToString('x2') }) } finally { $file.Dispose(); $sha.Dispose() }
    if (-not $want -or $have -ne $want) { throw "spoondrive install: checksum mismatch for $name.zip" }
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    [IO.Compression.ZipFile]::ExtractToDirectory($zip, $work)
    $from = Join-Path $work $name

    # The driver. Windows asks for it in a window of its own.
    $fsp = [Microsoft.Win32.RegistryKey]::OpenBaseKey('LocalMachine', 'Registry32').OpenSubKey('SOFTWARE\WinFsp')
    if (-not $fsp -or -not $fsp.GetValue('InstallDir')) {
      Write-Host 'Installing WinFsp, the driver that gives the drive its letter. Windows asks you to allow it.'
      $msi = Get-ChildItem -LiteralPath $from -Filter 'winfsp-*.msi' | Select-Object -First 1
      try { $p = Start-Process msiexec.exe -ArgumentList "/i `"$($msi.FullName)`" /qn /norestart" -Verb RunAs -Wait -PassThru }
      catch { throw 'spoondrive install: Windows was not allowed to install WinFsp, and nothing was installed. Run this again and choose Yes' }
      if ($p.ExitCode -notin 0, 3010) { throw "spoondrive install: the installation of WinFsp failed with $($p.ExitCode), and nothing was installed" }
    }

    [void][IO.Directory]::CreateDirectory($dir)
    & $sweep
    # A drive that is up ends with the old program and comes back with the new one. While a program has a file open there,
    # it stays up and nothing changes.
    if ([IO.File]::Exists($exe)) {
      $said = & $run @('status', '--json')
      $up = "$said" -match '"running":\s*true'
      if ($up) {
        $said = & $run @('down')
        if ($LASTEXITCODE -ne 0) { $up = $false; throw "spoondrive install: the drive is in use, and nothing was changed`n$($said -join "`n")" }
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
        [IO.File]::Copy((Join-Path $from $p), $to)
      }
    } catch {
      # Then the old ones go on.
      foreach ($m in $moved) { [IO.File]::Delete($m[1]); [IO.File]::Move($m[0], $m[1]) }
      throw
    }
    foreach ($f in 'LICENSE', 'THIRD_PARTY_NOTICES.md', 'WinFsp-License.txt', 'uninstall.ps1') { [IO.File]::Copy((Join-Path $from $f), (Join-Path $dir $f), $true) }
    & $sweep
  } finally {
    $web.Dispose()
    if ($up) { [void](& $run @('up')) }
    if ([IO.Directory]::Exists($work)) { [IO.Directory]::Delete($work, $true) }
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
  $menu = [Environment]::GetFolderPath('Programs')
  if ($menu) {
    $link = (New-Object -ComObject WScript.Shell).CreateShortcut((Join-Path $menu 'spoondrive.lnk'))
    $link.TargetPath = $exe
    $link.WorkingDirectory = $env:USERPROFILE
    $link.Description = 'SharePoint as a drive'
    $link.Save()
  }
  # The entry in "Installed apps".
  $key = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey('Software\Microsoft\Windows\CurrentVersion\Uninstall\spoondrive')
  $shell = Join-Path $env:windir 'System32\WindowsPowerShell\v1.0\powershell.exe'
  $remove = Join-Path $dir 'uninstall.ps1'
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
  Write-Host "Installed $exe, version $version"
  # Where nobody looks, as in a script, it is only installed.
  if ($env:SPOONDRIVE_SETUP -eq 'no' -or [Console]::IsOutputRedirected -or [Console]::IsInputRedirected) { Write-Host "`nNext: spoondrive"; return }
  Write-Host ''
  & $exe
}
