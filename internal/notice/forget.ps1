# Takes away the entry and the picture that the notifications needed, and the folder if nothing else is in it.
$key = 'HKCU:\Software\Classes\AppUserModelId\spoondrive'
if (Test-Path $key) { Remove-Item $key }
$folder = Join-Path $env:LOCALAPPDATA 'spoondrive'
$picture = Join-Path $folder 'icon.png'
if (Test-Path $picture) { Remove-Item $picture }
if ((Test-Path $folder) -and -not (Get-ChildItem -Force $folder)) { [IO.Directory]::Delete($folder) }
