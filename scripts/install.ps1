$ErrorActionPreference = 'Stop'
$Repo = if ($env:MRCODE_REPOSITORY) { $env:MRCODE_REPOSITORY } else { 'culturesouq/mr-code' }
$Version = if ($env:MRCODE_VERSION) { $env:MRCODE_VERSION } else { 'latest' }
$InstallDir = if ($env:MRCODE_INSTALL_DIR) { $env:MRCODE_INSTALL_DIR } else { Join-Path $HOME '.local\bin' }
$Api = "https://api.github.com/repos/$Repo/releases"
$Release = if ($Version -eq 'latest') { Invoke-RestMethod "$Api/latest" } else { Invoke-RestMethod "$Api/tags/$Version" }
$Asset = $Release.assets | Where-Object { $_.name -eq 'mrcode_windows_amd64.zip' } | Select-Object -First 1
if (-not $Asset) { throw 'No Windows amd64 release archive found.' }
$Temp = Join-Path ([IO.Path]::GetTempPath()) ([guid]::NewGuid().ToString())
New-Item -ItemType Directory -Path $Temp | Out-Null
try {
  Invoke-WebRequest $Asset.browser_download_url -OutFile (Join-Path $Temp 'release.zip')
  Expand-Archive (Join-Path $Temp 'release.zip') -DestinationPath $Temp
  New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
  Copy-Item (Join-Path $Temp 'mrcode.exe') (Join-Path $InstallDir 'mrcode.exe') -Force
  Write-Host "Installed Mr. Code to $(Join-Path $InstallDir 'mrcode.exe'). Add $InstallDir to PATH if needed."
} finally {
  Remove-Item $Temp -Recurse -Force -ErrorAction SilentlyContinue
}
