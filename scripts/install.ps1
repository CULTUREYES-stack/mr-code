param([string]$Version)
$ErrorActionPreference = 'Stop'
$Repo = if ($env:MRCODE_REPOSITORY) { $env:MRCODE_REPOSITORY } else { 'CULTUREYES-stack/mr-code' }
if (-not $Version) { $Version = if ($env:MRCODE_VERSION) { $env:MRCODE_VERSION } else { 'latest' } }
if ($Version -ne 'latest') {
  $Version = 'v' + ($Version -replace '^v', '')
  if ($Version -notmatch '^v\d+\.\d+\.\d+(-[0-9A-Za-z.]+)?$') { throw 'Use a release tag such as v1.6.0.' }
}
$InstallDir = if ($env:MRCODE_INSTALL_DIR) { $env:MRCODE_INSTALL_DIR } else { Join-Path $HOME '.local\bin' }
$Api = "https://api.github.com/repos/$Repo/releases"
$Release = if ($Version -eq 'latest') { Invoke-RestMethod "$Api/latest" } else { Invoke-RestMethod "$Api/tags/$Version" }
$NativeArch = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
$Arch = switch ($NativeArch) {
  'AMD64' { 'amd64' }
  'ARM64' { 'arm64' }
  default { throw "Unsupported Windows architecture: $NativeArch" }
}
$Asset = $Release.assets | Where-Object { $_.name -eq "mrcode_windows_$Arch.zip" } | Select-Object -First 1
if (-not $Asset -and $Arch -eq 'arm64') {
  $Asset = $Release.assets | Where-Object { $_.name -eq 'mrcode_windows_amd64.zip' } | Select-Object -First 1
}
if (-not $Asset) { throw "No Windows $Arch release archive found." }
$Checksums = $Release.assets | Where-Object { $_.name -eq 'checksums.txt' } | Select-Object -First 1
if (-not $Checksums) { throw 'Release has no checksums.txt.' }
$Temp = Join-Path ([IO.Path]::GetTempPath()) ([guid]::NewGuid().ToString())
New-Item -ItemType Directory -Path $Temp | Out-Null
$Raw = "https://raw.githubusercontent.com/$Repo/main"
$Staged = $null
try {
  $Archive = Join-Path $Temp 'release.zip'
  $ChecksumFile = Join-Path $Temp 'checksums.txt'
  Invoke-WebRequest $Checksums.browser_download_url -OutFile $ChecksumFile
  $Signature = $Release.assets | Where-Object { $_.name -eq 'checksums.txt.sig' } | Select-Object -First 1
  if ($Signature) {
    $SigFile = Join-Path $Temp 'checksums.txt.sig'
    $CertFile = Join-Path $Temp 'release-cert.pem'
    Invoke-WebRequest $Signature.browser_download_url -OutFile $SigFile
    Invoke-WebRequest "$Raw/scripts/release-cert.pem" -OutFile $CertFile
    $Cert = New-Object System.Security.Cryptography.X509Certificates.X509Certificate2 -ArgumentList $CertFile
    $Rsa = $Cert.PublicKey.Key -as [System.Security.Cryptography.RSACryptoServiceProvider]
    if (-not $Rsa -or -not $Rsa.VerifyData([IO.File]::ReadAllBytes($ChecksumFile), [System.Security.Cryptography.SHA256]::Create(), [IO.File]::ReadAllBytes($SigFile))) {
      throw 'Release checksums signature verification failed.'
    }
  } else {
    $PinFile = Join-Path $Temp 'checksums.pin'
    Invoke-WebRequest "$Raw/scripts/checksums.pin" -OutFile $PinFile
    if ($Version -eq 'latest') {
      $Pin = (Get-Content $PinFile | Where-Object { $_ -match '^[^\s#]+\s+[a-fA-F0-9]{64}\s*$' } | Select-Object -Last 1)
    } else {
      $Pin = (Get-Content $PinFile | Where-Object { $_ -match ("^" + [regex]::Escape($Version) + "\s+[a-fA-F0-9]{64}\s*$") } | Select-Object -Last 1)
    }
    if ($Pin) { $Pin = ($Pin -replace '^[^\s#]+\s+', '').Trim() }
    if (-not $Pin -or (Get-FileHash $ChecksumFile -Algorithm SHA256).Hash -ne $Pin) {
      throw 'Release checksums pin verification failed.'
    }
  }
  Invoke-WebRequest $Asset.browser_download_url -OutFile $Archive
  $Name = [regex]::Escape($Asset.name)
  $Expected = Get-Content $ChecksumFile | ForEach-Object {
    if ($_ -match "^([a-fA-F0-9]{64})\s+\*?$Name$") { $Matches[1] }
  } | Select-Object -First 1
  if (-not $Expected -or (Get-FileHash $Archive -Algorithm SHA256).Hash -ne $Expected) {
    throw 'Release checksum verification failed.'
  }
  Expand-Archive $Archive -DestinationPath $Temp
  New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
  $Target = Join-Path $InstallDir 'mrcode.exe'
  $Staged = Join-Path $InstallDir ("mrcode-" + [guid]::NewGuid() + ".exe")
  Copy-Item (Join-Path $Temp 'mrcode.exe') $Staged
  $Candidate = & $Staged --version
  if ($LASTEXITCODE -ne 0 -or $Candidate -ne ("mrcode " + ($Release.tag_name -replace '^v', ''))) {
    throw 'Downloaded executable did not identify itself.'
  }
  $NodCandidate = & $Staged nod-daemon --version
  if ($LASTEXITCODE -ne 0 -or "$NodCandidate" -notlike 'mrcode nod *') {
    throw 'Downloaded executable has no phone remote built in.'
  }
  if (Test-Path $Target) {
    $Backup = Join-Path $InstallDir ("mrcode-previous-" + [guid]::NewGuid() + ".exe")
    [IO.File]::Replace($Staged, $Target, $Backup)
    $Started = $false
    try { & $Target --version | Out-Null; $Started = $LASTEXITCODE -eq 0 } catch { }
    if (-not $Started) {
      [IO.File]::Replace($Backup, $Target, [NullString]::Value)
      throw 'Update failed, rolled back to previous version.'
    }
    # Windows keeps it while an open window still runs it.
    Remove-Item $Backup -Force -ErrorAction SilentlyContinue
    $Action = 'Updated'
  } else {
    [IO.File]::Move($Staged, $Target)
    $Started = $false
    try { & $Target --version | Out-Null; $Started = $LASTEXITCODE -eq 0 } catch { }
    if (-not $Started) {
      Remove-Item $Target -Force
      throw "The program did not start from $InstallDir; nothing was installed."
    }
    $Action = 'Installed'
  }
  Write-Host "$Action $Candidate at $Target. Add $InstallDir to PATH if needed."
} finally {
  if ($Staged -and (Test-Path $Staged)) { Remove-Item $Staged -Force }
  Remove-Item $Temp -Recurse -Force -ErrorAction SilentlyContinue
}
