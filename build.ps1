$ErrorActionPreference = "Stop"
$env:CGO_ENABLED = "0"
$env:GOOS = "windows"
$env:GOARCH = "amd64"

Push-Location $PSScriptRoot
try {
    New-Item -ItemType Directory -Force -Path "dist" | Out-Null
    go test -mod=vendor ./...
    go build -mod=vendor -trimpath -ldflags="-s -w -H=windowsgui" -o "dist/VoiceInput.exe" ./cmd/voiceinput
    Write-Host "Built: $PSScriptRoot\dist\VoiceInput.exe"
} finally {
    Pop-Location
}
