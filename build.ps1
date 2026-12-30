# Build static zero-dependency binaries for Windows and Linux (x86_64, ARM64, ARMv7)
$ErrorActionPreference = "Stop"
if (Test-Path "C:\Program Files\Go\bin") {
  $env:Path = "C:\Program Files\Go\bin;" + $env:Path
}
$env:CGO_ENABLED = "0"

New-Item -ItemType Directory -Force -Path ".\bin" | Out-Null

$targets = @(
  @{ GOOS = "windows"; GOARCH = "amd64"; GOARM = "";  OUT = ".\bin\rssh-windows-amd64.exe" },
  @{ GOOS = "linux";   GOARCH = "amd64"; GOARM = "";  OUT = ".\bin\rssh-linux-amd64" },
  @{ GOOS = "linux";   GOARCH = "arm64"; GOARM = "";  OUT = ".\bin\rssh-linux-arm64" },
  @{ GOOS = "linux";   GOARCH = "arm";   GOARM = "7"; OUT = ".\bin\rssh-linux-armv7" }
)

foreach ($t in $targets) {
  $env:GOOS = $t.GOOS
  $env:GOARCH = $t.GOARCH
  if ($t.GOARM -ne "") { $env:GOARM = $t.GOARM } else { Remove-Item Env:GOARM -ErrorAction SilentlyContinue }
  Write-Host "Building $($t.OUT) ($($t.GOOS)/$($t.GOARCH))..."
  go build -trimpath -ldflags="-s -w" -o $t.OUT ./cmd/rssh
}

Remove-Item Env:GOOS -ErrorAction SilentlyContinue
Remove-Item Env:GOARCH -ErrorAction SilentlyContinue
Remove-Item Env:GOARM -ErrorAction SilentlyContinue

Copy-Item -Force ".\bin\rssh-windows-amd64.exe" ".\bin\rssh.exe"
Get-ChildItem ".\bin" | Select-Object Name, @{Name="SizeMB";Expression={[math]::Round($_.Length / 1MB, 2)}}
