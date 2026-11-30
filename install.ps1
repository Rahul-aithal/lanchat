# Install lanchat on Windows (PowerShell):
#   irm https://lanchat.devaithal.tech/install.ps1 | iex
$ErrorActionPreference = 'Stop'
$arch = if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64') { 'arm64' } else { 'amd64' }
$dir = Join-Path $env:LOCALAPPDATA 'Programs\lanchat'
New-Item -ItemType Directory -Force -Path $dir | Out-Null
$url = "https://github.com/Rahul-aithal/lanchat/releases/latest/download/lanchat-windows-$arch.exe"
Write-Host "Downloading $url"
Invoke-WebRequest -Uri $url -OutFile (Join-Path $dir 'lanchat.exe') -UseBasicParsing
$userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
if (($userPath -split ';') -notcontains $dir) {
  $newPath = if ($userPath) { "$userPath;$dir" } else { $dir }
  [Environment]::SetEnvironmentVariable('Path', $newPath, 'User')
  Write-Host "Added $dir to your PATH. Open a new terminal window to use it."
}
Write-Host "Installed. Run: lanchat"
