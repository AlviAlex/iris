$ErrorActionPreference = "Stop"

Write-Host "==> Running go vet..."
go vet ./...
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

Write-Host "==> Running uncached Go tests (harness + unit + integration)..."
go test -count=1 -v ./...
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

Write-Host "==> Building React + TypeScript frontend..."
Push-Location web
try {
    npm run build
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
} finally {
    Pop-Location
}

Write-Host "==> Verification complete: ALL CHECKS PASSED."

