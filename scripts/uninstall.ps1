# Removes spoondrive from Windows, for this user: the drive, the sign-in, the settings and the copies, and then the program.
# Nothing on SharePoint changes. "Installed apps" in the settings of Windows runs it, and it is beside the program. WinFsp has
# an entry of its own there, because other programs may use it.
& {
  $ErrorActionPreference = 'Stop'
  $entry = 'Software\Microsoft\Windows\CurrentVersion\Uninstall\spoondrive'
  try {
    $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey($entry)
    if (-not $key) { throw 'spoondrive is not installed for this user' }
    $dir = [string]$key.GetValue('InstallLocation')
    $key.Dispose()
    $exe = Join-Path $dir 'spoondrive.exe'
    if ([IO.File]::Exists($exe)) {
      # Where somebody looks it asks, and says which programs still use the drive.
      $words = if ([Console]::IsInputRedirected) { @('reset', '--yes') } else { @('reset') }
      # It would say how to begin anew.
      $env:SPOONDRIVE_UNINSTALL = '1'
      & { $ErrorActionPreference = 'Continue'; & $exe @words }
      if ($LASTEXITCODE -ne 0) { throw 'spoondrive is still installed' }
    }
    # Programs that ask it something, such as an agent, keep it running, and Windows does not delete what runs.
    Get-Process spoondrive, spoondrivew -ErrorAction SilentlyContinue | Where-Object { $_.Path -and [IO.Path]::GetDirectoryName($_.Path) -eq $dir } | Stop-Process -Force -ErrorAction SilentlyContinue
    foreach ($f in 'spoondrive.exe', 'spoondrivew.exe', 'spoondrive-LICENSE.txt', 'spoondrive-THIRD_PARTY_NOTICES.md', 'spoondrive-WinFsp-License.txt', 'spoondrive-uninstall.ps1') {
      $f = Join-Path $dir $f
      # The program may still be ending.
      for ($n = 0; [IO.File]::Exists($f); $n++) { try { [IO.File]::Delete($f) } catch { if ($n -ge 50) { throw }; Start-Sleep -Milliseconds 100 } }
    }
    foreach ($f in [IO.Directory]::GetFiles($dir, 'spoondrive*')) { if ($f -match '\\spoondrivew?\.exe\.\d+\.(old|new)$') { try { [IO.File]::Delete($f) } catch { } } }
    # Only an empty folder goes. What somebody else put there stays.
    if (-not [IO.Directory]::GetFileSystemEntries($dir)) { try { [IO.Directory]::Delete($dir) } catch { } }
    $link = Join-Path ([Environment]::GetFolderPath('Programs')) 'spoondrive.lnk'
    if ([IO.File]::Exists($link)) { [IO.File]::Delete($link) }
    $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true)
    if ($key) {
      $path = [string]$key.GetValue('Path', '', 'DoNotExpandEnvironmentNames')
      $rest = @($path -split ';' | Where-Object { $_ -ne $dir }) -join ';'
      if ($rest -ne $path) {
        $key.SetValue('Path', $rest, 'ExpandString')
        # Setting any variable this way tells the running programs that the environment has changed.
        [Environment]::SetEnvironmentVariable('SPOONDRIVE_PATH', $null, 'User')
      }
      $key.Dispose()
    }
    [Microsoft.Win32.Registry]::CurrentUser.DeleteSubKey($entry, $false)
    Write-Host 'spoondrive is removed.'
  } catch {
    # The window that Windows opened for this closes with it, and nobody could read why.
    if ([Console]::IsInputRedirected) { throw }
    Write-Host "$_"
    [void](Read-Host 'Press Enter to close')
  }
}
