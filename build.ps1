# Build static zero-dependency CLI + GUI binaries and packages for Windows and Linux.
# Outputs:
#   bin/    - raw executables (CLI "rssh" and GUI "rssh-ui" for each target)
#   dist/   - portable archives (Windows .zip, Linux .tar.gz) and installers (.exe, .deb)
$ErrorActionPreference = "Stop"
if (Test-Path "C:\Program Files\Go\bin") {
  $env:Path = "C:\Program Files\Go\bin;" + $env:Path
}
$Root = Split-Path -Parent $MyInvocation.MyCommand.Path
Set-Location $Root
$env:CGO_ENABLED = "0"

$Version = "1.0.0"
$m = Select-String -Path ".\cmd\rssh\main.go" -Pattern '^const version = "([^"]+)"' | Select-Object -First 1
if ($m) { $Version = $m.Matches[0].Groups[1].Value }

New-Item -ItemType Directory -Force -Path ".\bin", ".\dist" | Out-Null

$targets = @(
  @{ GOOS = "windows"; GOARCH = "amd64"; GOARM = "";  Label = "windows-amd64"; Ext = ".exe" },
  @{ GOOS = "linux";   GOARCH = "amd64"; GOARM = "";  Label = "linux-amd64";   Ext = "" },
  @{ GOOS = "linux";   GOARCH = "arm64"; GOARM = "";  Label = "linux-arm64";   Ext = "" },
  @{ GOOS = "linux";   GOARCH = "arm";   GOARM = "7"; Label = "linux-armv7";   Ext = "" }
)

try {
  foreach ($t in $targets) {
    $env:GOOS = $t.GOOS
    $env:GOARCH = $t.GOARCH
    if ($t.GOARM -ne "") { $env:GOARM = $t.GOARM } else { Remove-Item Env:GOARM -ErrorAction SilentlyContinue }

    $cliOut = ".\bin\rssh-$($t.Label)$($t.Ext)"
    $guiOut = ".\bin\rssh-ui-$($t.Label)$($t.Ext)"
    Write-Host "Building $cliOut ($($t.GOOS)/$($t.GOARCH))..."
    go build -trimpath "-ldflags=-s -w" -o $cliOut ./cmd/rssh
    if ($LASTEXITCODE -ne 0) { throw "go build failed for $cliOut" }

    $guiLd = "-s -w"
    if ($t.GOOS -eq "windows") { $guiLd = "-s -w -H=windowsgui" }
    Write-Host "Building $guiOut ($($t.GOOS)/$($t.GOARCH))..."
    go build -trimpath "-ldflags=$guiLd" -o $guiOut ./cmd/rssh-ui
    if ($LASTEXITCODE -ne 0) { throw "go build failed for $guiOut" }
  }
} finally {
  Remove-Item Env:GOOS -ErrorAction SilentlyContinue
  Remove-Item Env:GOARCH -ErrorAction SilentlyContinue
  Remove-Item Env:GOARM -ErrorAction SilentlyContinue
}

# Convenience copies for local Windows use.
Copy-Item -Force ".\bin\rssh-windows-amd64.exe" ".\bin\rssh.exe"
Copy-Item -Force ".\bin\rssh-ui-windows-amd64.exe" ".\bin\rssh-ui.exe"

# 1. Windows portable ZIP (files at archive root so the installer can extract it directly).
$winStage = ".\dist\stage\rssh-$Version-windows-amd64"
Remove-Item -Recurse -Force $winStage -ErrorAction SilentlyContinue
New-Item -ItemType Directory -Force -Path $winStage | Out-Null
Copy-Item -Force ".\bin\rssh-windows-amd64.exe" (Join-Path $winStage "rssh.exe")
Copy-Item -Force ".\bin\rssh-ui-windows-amd64.exe" (Join-Path $winStage "rssh-ui.exe")
Copy-Item -Force ".\README.md" (Join-Path $winStage "README.md")
Copy-Item -Force ".\LICENSE" (Join-Path $winStage "LICENSE")

$winZip = ".\dist\rssh-$Version-windows-amd64.zip"
Remove-Item -Force $winZip -ErrorAction SilentlyContinue
Compress-Archive -Path (Join-Path $winStage "*") -DestinationPath $winZip -CompressionLevel Optimal
Write-Host "Packaged $winZip"

# 2. Windows self-contained installer (embeds the portable ZIP payload).
$payloadDir = ".\cmd\rssh-installer\payload"
$payloadZip = Join-Path $payloadDir "rssh-windows-amd64.zip"
try {
  Copy-Item -Force $winZip $payloadZip
  $env:GOOS = "windows"
  $env:GOARCH = "amd64"
  Write-Host "Building Windows installer..."
  go build -trimpath "-ldflags=-s -w -H=windowsgui" -o ".\bin\rssh-setup-windows-amd64.exe" ./cmd/rssh-installer
  if ($LASTEXITCODE -ne 0) { throw "go build failed for rssh-setup-windows-amd64.exe" }
  Copy-Item -Force ".\bin\rssh-setup-windows-amd64.exe" ".\dist\rssh-setup-$Version-windows-amd64.exe"
  Write-Host "Packaged .\dist\rssh-setup-$Version-windows-amd64.exe"
} finally {
  Remove-Item -Force $payloadZip -ErrorAction SilentlyContinue
  Remove-Item Env:GOOS -ErrorAction SilentlyContinue
  Remove-Item Env:GOARCH -ErrorAction SilentlyContinue
}

# 3. Linux portable tar.gz + .deb packages (run the POSIX packaging script through WSL).
$wsl = Get-Command wsl.exe -ErrorAction SilentlyContinue
if ($wsl) {
  $repoPath = (Resolve-Path $Root).Path
  $wslPath = $repoPath -replace '\\', '/'
  if ($wslPath -match '^([A-Za-z]):/(.*)$') {
    $wslPath = "/mnt/" + $Matches[1].ToLower() + "/" + $Matches[2]
  }
  $wslPath = $wslPath.Replace("'", "'\''")
  $wslCmd = "cd '$wslPath' && sh ./deploy/linux/package.sh"
  Write-Host "Packaging Linux tarballs and .deb packages via WSL..."
  & wsl.exe -e sh -lc $wslCmd
  if ($LASTEXITCODE -ne 0) {
    Write-Warning "Linux packaging via WSL failed (exit $LASTEXITCODE). Run build.sh on a Linux host to produce .deb/.tar.gz packages."
  }
} else {
  Write-Warning "WSL not found; skipped Linux .deb/.tar.gz packaging. Run build.sh on Linux to produce them."
}

Write-Host ""
Write-Host "Packaged outputs:"
Get-ChildItem ".\dist" -File | Sort-Object Name | Select-Object Name, @{Name = "SizeMB"; Expression = { [math]::Round($_.Length / 1MB, 2) } } | Format-Table -AutoSize
Write-Host "Raw binaries:"
Get-ChildItem ".\bin" -File | Sort-Object Name | Select-Object Name, @{Name = "SizeMB"; Expression = { [math]::Round($_.Length / 1MB, 2) } } | Format-Table -AutoSize
