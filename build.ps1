$ErrorActionPreference = "Stop"

Push-Location $PSScriptRoot
try {
    New-Item -ItemType Directory -Force -Path "dist" | Out-Null
    go test -mod=vendor ./...
    go build -mod=vendor -trimpath -ldflags="-s -w -H=windowsgui" -o "dist/VoiceInput.exe" ./cmd/voiceinput
    Write-Host "Built: $PSScriptRoot\dist\VoiceInput.exe"
} finally {
    Pop-Location
}
