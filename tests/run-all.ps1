<#
.SYNOPSIS
    InfoFlow unified cross-platform test runner (Windows PowerShell 5.1+ compatible).

.DESCRIPTION
    Executes InfoFlow's layered test suites with isolated Docker Compose test infrastructure
    (project: infoflow-test, loopback 1xxxx ports, tmpfs PostgreSQL, guaranteed cleanup).

.PARAMETER Mode
    Test mode to execute:
      - unit        : Deploy/config guards + Go unit + Rust agent + Frontend typecheck/unit/build (default)
      - integration : Ephemeral Postgres/Redis (`deps` profile) + Go integration tests
      - e2e         : Ephemeral full-stack (`fullstack` profile) + Black-box HTTP/SSE/Security E2E suite
      - all         : All layers (unit -> integration -> reset -> e2e)

.PARAMETER Coverage
    Enable coverage collection for Go unit tests and Frontend Vitest suite.

.PARAMETER KeepContainers
    Keep isolated Docker Compose test containers running after completion for debugging.

.PARAMETER SkipBuild
    Skip `--build` when starting the `fullstack` Docker Compose stack (reuses existing images).

.PARAMETER ProjectName
    Docker Compose project name (default: infoflow-test).

.PARAMETER Parallel
    Maximum parallel workers for Go (`-p`) and Cargo (`-j`). Defaults to
    `INFOFLOW_TEST_PARALLEL` env var if set, otherwise `4`.

.EXAMPLE
    .\tests\run-all.ps1
    .\tests\run-all.ps1 -Mode unit -Coverage
    .\tests\run-all.ps1 -Mode unit -Parallel 2
    .\tests\run-all.ps1 -Mode integration
    .\tests\run-all.ps1 -Mode e2e -SkipBuild
    .\tests\run-all.ps1 -Mode all
#>
[CmdletBinding()]
param(
    [ValidateSet('unit', 'integration', 'e2e', 'all')]
    [string]$Mode = 'unit',

    [switch]$Coverage,
    [switch]$KeepContainers,
    [switch]$SkipBuild,

    [ValidateRange(1, 128)]
    [int]$Parallel = 4,

    [string]$ProjectName = 'infoflow-test'
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

if ((-not $PSBoundParameters.ContainsKey('Parallel')) -and $env:INFOFLOW_TEST_PARALLEL) {
    $parsedParallel = 0
    if ((-not [int]::TryParse($env:INFOFLOW_TEST_PARALLEL, [ref]$parsedParallel)) -or ($parsedParallel -lt 1)) {
        throw "Invalid INFOFLOW_TEST_PARALLEL value '$($env:INFOFLOW_TEST_PARALLEL)'. Expected a positive integer."
    }
    $Parallel = $parsedParallel
}

$ScriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$RepoRoot = Split-Path -Parent $ScriptDir
$ComposeFile = Join-Path $ScriptDir 'docker-compose.test.yml'
$ReportsDir = Join-Path $ScriptDir 'reports'
$BackendDir = Join-Path $RepoRoot 'backend'
$FrontendDir = Join-Path $RepoRoot 'frontend'
$AgentManifest = Join-Path (Join-Path $RepoRoot 'agent') 'Cargo.toml'

$PgPort = if ($env:INFOFLOW_TEST_PG_PORT) { $env:INFOFLOW_TEST_PG_PORT } else { '15432' }
$RedisPort = if ($env:INFOFLOW_TEST_REDIS_PORT) { $env:INFOFLOW_TEST_REDIS_PORT } else { '16379' }
$ApiPort = if ($env:INFOFLOW_TEST_API_PORT) { $env:INFOFLOW_TEST_API_PORT } else { '18080' }
$WebPort = if ($env:INFOFLOW_TEST_WEB_PORT) { $env:INFOFLOW_TEST_WEB_PORT } else { '13000' }

$Results = New-Object System.Collections.ArrayList
$TotalTimer = [System.Diagnostics.Stopwatch]::StartNew()
$script:ComposeStarted = $false
$script:LastStepPassed = $false

function Resolve-PythonCommand {
    if (Get-Command 'python' -ErrorAction SilentlyContinue) {
        return @{ Exe = 'python'; Prefix = @() }
    }
    if (Get-Command 'python3' -ErrorAction SilentlyContinue) {
        return @{ Exe = 'python3'; Prefix = @() }
    }
    if (Get-Command 'py' -ErrorAction SilentlyContinue) {
        return @{ Exe = 'py'; Prefix = @('-3') }
    }
    throw 'Python 3 is required to run deploy/config and E2E suites but was not found in PATH.'
}

function Test-HasRaceSupport {
    $hasGcc = $null -ne (Get-Command 'gcc' -ErrorAction SilentlyContinue)
    return $hasGcc
}

function Invoke-Native {
    param(
        [Parameter(Mandatory = $true)][string]$Exe,
        [Parameter(Mandatory = $true)][string[]]$ArgList
    )
    if (-not (Get-Command $Exe -ErrorAction SilentlyContinue)) {
        throw "Required executable '$Exe' was not found in PATH."
    }
    $prevEap = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
        $global:LASTEXITCODE = 0
        & $Exe @ArgList
        $code = $LASTEXITCODE
    }
    finally {
        $ErrorActionPreference = $prevEap
    }
    if ($code -ne 0) {
        throw "Command '$Exe $($ArgList -join ' ')' exited with code $code"
    }
}

function Invoke-TestStep {
    param(
        [Parameter(Mandatory = $true)][string]$Name,
        [Parameter(Mandatory = $true)][string]$WorkDir,
        [Parameter(Mandatory = $true)][scriptblock]$Action
    )

    Write-Host ''
    Write-Host "================================================================" -ForegroundColor Cyan
    Write-Host "[INFO] Running step: $Name" -ForegroundColor Cyan
    Write-Host "================================================================" -ForegroundColor Cyan

    $sw = [System.Diagnostics.Stopwatch]::StartNew()
    $status = 'PASS'
    $errMsg = ''

    Push-Location -LiteralPath $WorkDir
    try {
        & $Action
    }
    catch {
        $status = 'FAIL'
        $errMsg = $_.Exception.Message
        Write-Host "[FAIL] $Name : $errMsg" -ForegroundColor Red
    }
    finally {
        Pop-Location
        $sw.Stop()
    }

    if ($status -eq 'PASS') {
        Write-Host ("[ OK ] {0} ({1:N2}s)" -f $Name, $sw.Elapsed.TotalSeconds) -ForegroundColor Green
    }

    $entry = New-Object PSObject -Property @{
        Step     = $Name
        Status   = $status
        Duration = ('{0:N2}s' -f $sw.Elapsed.TotalSeconds)
        Error    = $errMsg
    }
    $Results.Add($entry) | Out-Null
    $script:LastStepPassed = ($status -eq 'PASS')
}

function Stop-TestStack {
    param(
        [switch]$Force
    )
    if ((-not $script:ComposeStarted) -and (-not $Force)) {
        return
    }
    Write-Host "[INFO] Tearing down isolated Docker Compose stack ($ProjectName)..." -ForegroundColor Yellow
    $downArgs = @(
        'compose',
        '-p', $ProjectName,
        '-f', $ComposeFile,
        '--profile', 'deps',
        '--profile', 'fullstack',
        '--profile', 'agent-e2e',
        'down', '-v', '--remove-orphans'
    )
    $prevEap = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
        $global:LASTEXITCODE = 0
        & docker @downArgs
        $downCode = $LASTEXITCODE
    }
    finally {
        $ErrorActionPreference = $prevEap
    }
    if ($downCode -ne 0) {
        Write-Host "[WARN] docker compose down exited with code $downCode" -ForegroundColor Yellow
    }
    $script:ComposeStarted = $false
}

function Start-TestStack {
    param(
        [Parameter(Mandatory = $true)][string]$Profile,
        [switch]$Build
    )
    $script:ComposeStarted = $true
    $upArgs = @(
        'compose',
        '-p', $ProjectName,
        '-f', $ComposeFile,
        '--profile', $Profile,
        'up', '-d'
    )
    if ($Build) {
        $upArgs += '--build'
    }
    $upArgs += '--wait'
    Invoke-Native -Exe 'docker' -ArgList $upArgs
}

function Invoke-UnitLayer {
    $py = Resolve-PythonCommand
    $useRace = Test-HasRaceSupport

    if ($Coverage) {
        if (-not (Test-Path -LiteralPath $ReportsDir)) {
            New-Item -ItemType Directory -Path $ReportsDir -Force | Out-Null
        }
    }

    Invoke-TestStep -Name 'deploy-config-guard' -WorkDir $RepoRoot -Action {
        $pyArgs = @()
        $pyArgs += $py.Prefix
        $pyArgs += @('-m', 'unittest', 'discover', '-s', 'tests/e2e', '-p', 'deploy_config_suite.py', '-v')
        Invoke-Native -Exe $py.Exe -ArgList $pyArgs
    }

    Invoke-TestStep -Name 'backend-unit' -WorkDir $BackendDir -Action {
        Invoke-Native -Exe 'go' -ArgList @('vet', './...')
        $goArgs = @('test')
        if ($useRace) {
            $goArgs += '-race'
        }
        else {
            Write-Host '[WARN] gcc not found in PATH; running Go unit tests without -race.' -ForegroundColor Yellow
        }
        $goArgs += @('-p', "$Parallel", '-count=1')
        if ($Coverage) {
            $covOut = Join-Path $ReportsDir 'backend-coverage.out'
            $goArgs += "-coverprofile=$covOut"
        }
        $goArgs += './...'
        Invoke-Native -Exe 'go' -ArgList $goArgs
    }

    Invoke-TestStep -Name 'agent-unit' -WorkDir $RepoRoot -Action {
        Invoke-Native -Exe 'cargo' -ArgList @('test', '-j', "$Parallel", '--manifest-path', $AgentManifest)
    }

    Invoke-TestStep -Name 'frontend-typecheck' -WorkDir $FrontendDir -Action {
        Invoke-Native -Exe 'pnpm' -ArgList @('typecheck')
    }

    Invoke-TestStep -Name 'frontend-unit' -WorkDir $FrontendDir -Action {
        if ($Coverage) {
            Invoke-Native -Exe 'pnpm' -ArgList @('test:coverage')
        }
        else {
            Invoke-Native -Exe 'pnpm' -ArgList @('test')
        }
    }

    Invoke-TestStep -Name 'frontend-build' -WorkDir $FrontendDir -Action {
        Invoke-Native -Exe 'pnpm' -ArgList @('build')
    }
}

function Invoke-IntegrationLayer {
    $useRace = Test-HasRaceSupport

    Invoke-TestStep -Name 'docker-up-deps' -WorkDir $RepoRoot -Action {
        Start-TestStack -Profile 'deps'
    }
    if (-not $script:LastStepPassed) {
        return
    }

    $prevDbUrl = $env:INFOFLOW_TEST_DATABASE_URL
    $prevRedisUrl = $env:INFOFLOW_TEST_REDIS_URL
    try {
        $env:INFOFLOW_TEST_DATABASE_URL = "postgres://infoflow_test:infoflow_test_pw@127.0.0.1:$PgPort/infoflow_test?sslmode=disable"
        $env:INFOFLOW_TEST_REDIS_URL = "redis://:infoflow_test_redis_pw@127.0.0.1:$RedisPort/0"

        Invoke-TestStep -Name 'backend-integration' -WorkDir $BackendDir -Action {
            Invoke-Native -Exe 'go' -ArgList @('vet', '-tags=integration', './tests/integration/...')
            $goArgs = @('test', '-tags=integration')
            if ($useRace) {
                $goArgs += '-race'
            }
            else {
                Write-Host '[WARN] gcc not found in PATH; running Go integration tests without -race.' -ForegroundColor Yellow
            }
            $goArgs += @('-p', "$Parallel", '-count=1', '-v', './tests/integration/...')
            Invoke-Native -Exe 'go' -ArgList $goArgs
        }
    }
    finally {
        $env:INFOFLOW_TEST_DATABASE_URL = $prevDbUrl
        $env:INFOFLOW_TEST_REDIS_URL = $prevRedisUrl
    }
}

function Invoke-E2ELayer {
    $py = Resolve-PythonCommand

    Invoke-TestStep -Name 'docker-up-fullstack' -WorkDir $RepoRoot -Action {
        if ($SkipBuild) {
            Start-TestStack -Profile 'fullstack'
        }
        else {
            Start-TestStack -Profile 'fullstack' -Build
        }
    }
    if (-not $script:LastStepPassed) {
        return
    }

    $prevApiUrl = $env:INFOFLOW_TEST_URL
    $prevFeUrl = $env:INFOFLOW_FRONTEND_URL
    $prevReqFe = $env:INFOFLOW_REQUIRE_FRONTEND
    try {
        $env:INFOFLOW_TEST_URL = "http://127.0.0.1:$ApiPort"
        $env:INFOFLOW_FRONTEND_URL = "http://127.0.0.1:$WebPort"
        $env:INFOFLOW_REQUIRE_FRONTEND = '1'

        Invoke-TestStep -Name 'e2e-api-security' -WorkDir $RepoRoot -Action {
            $pyArgs = @()
            $pyArgs += $py.Prefix
            $pyArgs += @('-m', 'unittest', 'discover', '-s', 'tests/e2e', '-p', 'api_security_suite.py', '-v')
            Invoke-Native -Exe $py.Exe -ArgList $pyArgs
        }

        if (-not $script:LastStepPassed) {
            Write-Host '[INFO] Dumping tail of backend-test logs for failure diagnosis:' -ForegroundColor Yellow
            $prevEap = $ErrorActionPreference
            $ErrorActionPreference = 'Continue'
            try {
                & docker compose -p $ProjectName -f $ComposeFile --profile fullstack logs --tail 80 backend-test
            }
            finally {
                $ErrorActionPreference = $prevEap
            }
        }
    }
    finally {
        $env:INFOFLOW_TEST_URL = $prevApiUrl
        $env:INFOFLOW_FRONTEND_URL = $prevFeUrl
        $env:INFOFLOW_REQUIRE_FRONTEND = $prevReqFe
    }
}

try {
    Write-Host "[INFO] InfoFlow Unified Test Runner | Mode=$Mode | Coverage=$Coverage | Parallel=$Parallel | Project=$ProjectName" -ForegroundColor Cyan

    switch ($Mode) {
        'unit' {
            Invoke-UnitLayer
        }
        'integration' {
            Invoke-IntegrationLayer
        }
        'e2e' {
            Invoke-E2ELayer
        }
        'all' {
            Invoke-UnitLayer
            Invoke-IntegrationLayer
            # Reset ephemeral Postgres/Redis before E2E so first-run /auth/setup starts on a pristine DB.
            Stop-TestStack
            Invoke-E2ELayer
        }
    }
}
finally {
    if ($script:ComposeStarted) {
        if ($KeepContainers) {
            Write-Host "[WARN] -KeepContainers set; leaving Docker Compose project '$ProjectName' running." -ForegroundColor Yellow
            Write-Host "[INFO] Clean up manually with: docker compose -p $ProjectName -f tests/docker-compose.test.yml --profile fullstack down -v --remove-orphans" -ForegroundColor Yellow
        }
        else {
            Stop-TestStack
        }
    }
    $TotalTimer.Stop()
}

Write-Host ''
Write-Host '================================================================' -ForegroundColor Cyan
Write-Host '                    TEST EXECUTION SUMMARY                      ' -ForegroundColor Cyan
Write-Host '================================================================' -ForegroundColor Cyan
Write-Host ('{0,-28} {1,-10} {2,10}' -f 'STEP', 'STATUS', 'DURATION')
Write-Host ('{0,-28} {1,-10} {2,10}' -f ('-' * 28), ('-' * 10), ('-' * 10))

$FailedCount = 0
foreach ($row in $Results) {
    $color = 'Green'
    if ($row.Status -ne 'PASS') {
        $color = 'Red'
        $FailedCount++
    }
    Write-Host ('{0,-28} {1,-10} {2,10}' -f $row.Step, $row.Status, $row.Duration) -ForegroundColor $color
}

Write-Host ('{0,-28} {1,-10} {2,10}' -f ('-' * 28), ('-' * 10), ('-' * 10))
Write-Host ("Total steps: {0} | Failed: {1} | Elapsed: {2:N2}s" -f $Results.Count, $FailedCount, $TotalTimer.Elapsed.TotalSeconds)

if ($FailedCount -gt 0) {
    exit 1
}
exit 0
