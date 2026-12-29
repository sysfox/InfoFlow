param(
    [ValidateSet("api", "frontend", "embedded", "all")]
    [string]$Target = "all"
)

$ErrorActionPreference = "Stop"
$Root = Resolve-Path (Join-Path $PSScriptRoot "..")
$DistDir = Join-Path $Root "dist"
New-Item -ItemType Directory -Force -Path $DistDir | Out-Null

function Get-BuildLdflags {
    $AppVersion = "0.1.0"
    $BuildInfoFile = Join-Path $Root "backend\internal\buildinfo\buildinfo.go"
    if (Test-Path $BuildInfoFile) {
        $Match = Select-String -Path $BuildInfoFile -Pattern 'Version\s*=\s*"([^"]+)"' | Select-Object -First 1
        if ($Match -and $Match.Matches.Count -gt 0) {
            $AppVersion = $Match.Matches[0].Groups[1].Value
        }
    }
    $GitCommit = "dev"
    try {
        $Sha = (git -C $Root rev-parse --short HEAD 2>$null)
        if ($LASTEXITCODE -eq 0 -and $Sha) { $GitCommit = $Sha.Trim() }
    } catch {}
    $BuildDate = (Get-Date).ToUniversalTime().ToString("yyyy-MM-ddTHH:mm:ssZ")
    return "-s -w -X github.com/infoflow/infoflow/backend/internal/buildinfo.Version=$AppVersion -X github.com/infoflow/infoflow/backend/internal/buildinfo.Commit=$GitCommit -X github.com/infoflow/infoflow/backend/internal/buildinfo.BuildDate=$BuildDate"
}

function Build-Api {
    Write-Host "==> Building API-only backend binary..."
    $Ldflags = Get-BuildLdflags
    Push-Location (Join-Path $Root "backend")
    try {
        $env:CGO_ENABLED = "0"
        go build -trimpath -ldflags=$Ldflags -o (Join-Path $DistDir "infoflow-api.exe") ./cmd/infoflow
        if ($LASTEXITCODE -ne 0) { throw "go build failed" }
        $mb = [math]::Round((Get-Item (Join-Path $DistDir "infoflow-api.exe")).Length / 1MB, 2)
        Write-Host "    Built dist/infoflow-api.exe ($mb MB)"
    } finally {
        Pop-Location
    }
}

function Build-Frontend {
    Write-Host "==> Building standalone frontend SPA..."
    Push-Location (Join-Path $Root "frontend")
    try {
        pnpm build
        if ($LASTEXITCODE -ne 0) { throw "pnpm build failed" }
        Write-Host "    Built frontend/dist/"
    } finally {
        Pop-Location
    }
}

function Build-Embedded {
    Write-Host "==> Building all-in-one backend binary (embedded UI)..."
    $Ldflags = Get-BuildLdflags
    $EmbedDir = Join-Path $Root "backend\internal\webui\dist"
    if (Test-Path $EmbedDir) { Remove-Item -Recurse -Force $EmbedDir }
    Copy-Item -Recurse -Force (Join-Path $Root "frontend\dist") $EmbedDir
    Push-Location (Join-Path $Root "backend")
    try {
        $env:CGO_ENABLED = "0"
        go build -tags embed_ui -trimpath -ldflags=$Ldflags -o (Join-Path $DistDir "infoflow.exe") ./cmd/infoflow
        if ($LASTEXITCODE -ne 0) { throw "go build -tags embed_ui failed" }
        $mb = [math]::Round((Get-Item (Join-Path $DistDir "infoflow.exe")).Length / 1MB, 2)
        Write-Host "    Built dist/infoflow.exe ($mb MB)"
    } finally {
        Pop-Location
        if (Test-Path $EmbedDir) { Remove-Item -Recurse -Force $EmbedDir }
    }
}

switch ($Target) {
    "api"      { Build-Api }
    "frontend" { Build-Frontend }
    "embedded" { Build-Frontend; Build-Embedded }
    "all"      { Build-Api; Build-Frontend; Build-Embedded }
}
