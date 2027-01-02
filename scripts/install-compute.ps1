# InfoFlow Compute Node Agent Installer (Windows amd64)
# Usage (recommended):
#   $env:INFOFLOW_AUTH_CODE = 'ifac_...'
#   $env:INFOFLOW_MASTER    = 'https://infoflow.example.com'
#   irm https://infoflow.example.com/api/v1/agent/install-compute.ps1 | iex
#
# Notes:
# - Installs per-user under %LOCALAPPDATA%\InfoFlow\ComputeAgent (no admin required)
#   so the desktop tray agent has direct access to your user MATLAB license, Conda/Python
#   environments, and GPU without Session 0 isolation.
# - The authorization code is read strictly from $env:INFOFLOW_AUTH_CODE (never passed
#   as a plaintext CLI argument).
# - Unsigned binary notice: Windows Defender SmartScreen may warn on first launch;
#   SHA-256 integrity is strictly verified against the master release metadata before run.

[CmdletBinding()]
param(
    [string]$MasterUrl = "",
    [string]$NodeName = "",
    [string]$InstallDir = "",
    [string]$ConfigPath = "",
    [string]$LocalBinary = "",
    [switch]$NoAutostart,
    [switch]$Yes,
    [switch]$Upgrade,
    [switch]$Status,
    [switch]$Uninstall
)

$ErrorActionPreference = "Stop"

$DefaultMasterUrl = "__DEFAULT_MASTER_URL__"
if ($DefaultMasterUrl -match '^__DEFAULT_.*__$') {
    $DefaultMasterUrl = ""
}

$RunRegKey = "HKCU:\Software\Microsoft\Windows\CurrentVersion\Run"
$RunRegName = "InfoFlowComputeAgent"
$BinaryName = "infoflow-compute-agent.exe"

if ([string]::IsNullOrWhiteSpace($InstallDir)) {
    if ([string]::IsNullOrWhiteSpace($env:LOCALAPPDATA)) {
        throw "LOCALAPPDATA environment variable is not set."
    }
    $InstallDir = Join-Path $env:LOCALAPPDATA "InfoFlow\ComputeAgent"
}
$InstallExe = Join-Path $InstallDir $BinaryName
$DefaultConfigDir = Join-Path $InstallDir "config"
$IsCustomConfig = $false

if ([string]::IsNullOrWhiteSpace($ConfigPath)) {
    $ConfigDir = $DefaultConfigDir
    $ConfigPath = Join-Path $ConfigDir "config.toml"
} else {
    $IsCustomConfig = $true
    $ConfigDir = Split-Path -Parent $ConfigPath
}

function Write-Info([string]$Msg) { Write-Host "[INFO] $Msg" -ForegroundColor Cyan }
function Write-Ok([string]$Msg)   { Write-Host "[ OK ] $Msg" -ForegroundColor Green }
function Write-WarnMsg([string]$Msg) { Write-Host "[WARN] $Msg" -ForegroundColor Yellow }

function Test-ValidConfigPath([string]$PathValue) {
    if ([string]::IsNullOrWhiteSpace($PathValue)) {
        throw "Config path cannot be empty."
    }
    if (-not [System.IO.Path]::IsPathRooted($PathValue)) {
        throw "Config path must be an absolute path: '$PathValue'"
    }
    if ($PathValue.EndsWith('\') -or $PathValue.EndsWith('/')) {
        throw "Config path must point to a file, not a directory: '$PathValue'"
    }
    if ($PathValue -match '["\r\n]') {
        throw "Config path must not contain quotes or newlines: '$PathValue'"
    }
}

function Read-SecretFromPrompt([string]$PromptText) {
    $sec = Read-Host -Prompt $PromptText -AsSecureString
    $ptr = [System.IntPtr]::Zero
    try {
        $ptr = [System.Runtime.InteropServices.Marshal]::SecureStringToBSTR($sec)
        return [System.Runtime.InteropServices.Marshal]::PtrToStringBSTR($ptr)
    } finally {
        if ($ptr -ne [System.IntPtr]::Zero) {
            [System.Runtime.InteropServices.Marshal]::ZeroFreeBSTR($ptr)
        }
        $sec.Dispose()
    }
}

function Get-ComputeAgentProcesses {
    # Only match processes running from our own install path (never another user's or tool's same-named process).
    $procs = Get-Process -Name "infoflow-compute-agent" -ErrorAction SilentlyContinue | Where-Object {
        $procPath = $null
        try { $procPath = $_.Path } catch { $procPath = $null }
        $procPath -and ($procPath -ieq $InstallExe)
    }
    return @($procs)
}

function Stop-ComputeAgentProcess {
    $procs = Get-ComputeAgentProcesses
    if ($procs.Count -gt 0) {
        Write-Info "Stopping running infoflow-compute-agent process(es)..."
        foreach ($p in $procs) {
            try {
                Stop-Process -Id $p.Id -Force -ErrorAction Stop
            } catch {
                Write-WarnMsg "Could not stop PID $($p.Id): $($_.Exception.Message)"
            }
        }
        Start-Sleep -Milliseconds 600
    }
}

function Show-SmartScreenNotice {
    Write-Host ""
    Write-WarnMsg "SmartScreen notice: The first-phase Windows infoflow-compute-agent.exe is currently unsigned."
    Write-WarnMsg "If Windows Defender SmartScreen prompts when launching, verify this file came from your trusted"
    Write-WarnMsg "InfoFlow Master (SHA-256 was verified above), then choose 'More info' -> 'Run anyway'."
    Write-Host ""
}

function Install-LocalBinary([string]$SourcePath, [string]$DestExe) {
    if (-not (Test-Path -LiteralPath $SourcePath -PathType Leaf)) {
        throw "Local binary not found: $SourcePath"
    }
    $destDir = Split-Path -Parent $DestExe
    $destBase = [System.IO.Path]::GetFileNameWithoutExtension($DestExe)
    New-Item -ItemType Directory -Force -Path $destDir | Out-Null
    $tmp = Join-Path $destDir "$destBase.tmp.$PID.exe"
    try {
        Copy-Item -LiteralPath $SourcePath -Destination $tmp -Force
        & $tmp --version | Out-Null
        if ($LASTEXITCODE -ne 0) {
            throw "Local binary failed '--version' smoke check: $SourcePath"
        }
        Stop-ComputeAgentProcess
        Move-Item -LiteralPath $tmp -Destination $DestExe -Force
    } catch {
        if (Test-Path -LiteralPath $tmp) {
            Remove-Item -LiteralPath $tmp -Force -ErrorAction SilentlyContinue
        }
        throw
    }
    $ver = (& $DestExe --version 2>$null | Out-String).Trim()
    Write-Ok "Installed local binary to $DestExe ($ver)."
}

function Get-ComputeBinaryFromMaster([string]$Master, [string]$DestExe) {
    if (-not ($Master -match '^https?://')) {
        throw "Master URL must start with http:// or https://"
    }
    $isHttps = $Master.StartsWith("https://", [System.StringComparison]::OrdinalIgnoreCase)

    $metaUrl = "$Master/api/v1/agent/releases/latest?agent_kind=compute&os=windows&arch=amd64"
    Write-Info "Querying latest compute release from $metaUrl..."
    $metaResp = Invoke-WebRequest -Uri $metaUrl -Method Get -MaximumRedirection 0 -UseBasicParsing -ErrorAction Stop
    $payload = $metaResp.Content | ConvertFrom-Json

    $dlUrl = [string]$payload.data.download_url
    $expectedSha = [string]$payload.data.release.sha256
    $version = [string]$payload.data.release.version

    if ([string]::IsNullOrWhiteSpace($dlUrl)) {
        throw "Master returned no download_url for compute windows/amd64. Upload an infoflow-compute-agent-v...-windows-amd64.exe release first."
    }
    $expectedPrefix = "$Master/api/v1/agent/releases/"
    if (-not $dlUrl.StartsWith($expectedPrefix, [System.StringComparison]::OrdinalIgnoreCase)) {
        throw "Refusing to download binary from untrusted URL '$dlUrl' (expected prefix '$expectedPrefix')."
    }
    if ($isHttps -and (-not $dlUrl.StartsWith("https://", [System.StringComparison]::OrdinalIgnoreCase))) {
        throw "Refusing insecure downgrade when downloading release binary."
    }
    if (-not ($expectedSha -match '^[0-9a-fA-F]{64}$')) {
        throw "Master returned invalid SHA-256 checksum for release."
    }

    $destDir = Split-Path -Parent $DestExe
    $destBase = [System.IO.Path]::GetFileNameWithoutExtension($DestExe)
    New-Item -ItemType Directory -Force -Path $destDir | Out-Null
    $tmp = Join-Path $destDir "$destBase.tmp.$PID.exe"
    Write-Info "Downloading infoflow-compute-agent-v$version-windows-amd64.exe..."
    $prevProgress = $ProgressPreference
    try {
        try {
            $ProgressPreference = 'SilentlyContinue'
            Invoke-WebRequest -Uri $dlUrl -Method Get -MaximumRedirection 0 -UseBasicParsing -OutFile $tmp -ErrorAction Stop
        } finally {
            $ProgressPreference = $prevProgress
        }

        $actualSha = (Get-FileHash -LiteralPath $tmp -Algorithm SHA256).Hash.ToLowerInvariant()
        $expectedShaLc = $expectedSha.ToLowerInvariant()
        if ($actualSha -ne $expectedShaLc) {
            throw "SHA-256 verification failed! expected=$expectedShaLc actual=$actualSha"
        }
        Write-Ok "SHA-256 checksum verified ($($actualSha.Substring(0, 16))...)."

        & $tmp --version | Out-Null
        if ($LASTEXITCODE -ne 0) {
            throw "Downloaded binary failed '--version' smoke check."
        }
        Stop-ComputeAgentProcess
        Move-Item -LiteralPath $tmp -Destination $DestExe -Force
    } catch {
        if (Test-Path -LiteralPath $tmp) {
            Remove-Item -LiteralPath $tmp -Force -ErrorAction SilentlyContinue
        }
        throw
    }

    $ver = (& $DestExe --version 2>$null | Out-String).Trim()
    Write-Ok "Installed binary to $DestExe ($ver)."
}

function Register-DesktopAutostart([string]$ExePath, [string]$CfgPath) {
    if (-not (Test-Path -LiteralPath $RunRegKey)) {
        New-Item -Path $RunRegKey -Force | Out-Null
    }
    $cmd = "`"$ExePath`" run --config `"$CfgPath`""
    Set-ItemProperty -Path $RunRegKey -Name $RunRegName -Value $cmd -Type String
    Write-Ok "Registered per-user autostart at $RunRegKey\$RunRegName."
}

function Unregister-DesktopAutostart {
    if (Test-Path -LiteralPath $RunRegKey) {
        $existing = Get-ItemProperty -Path $RunRegKey -Name $RunRegName -ErrorAction SilentlyContinue
        if ($null -ne $existing) {
            Remove-ItemProperty -Path $RunRegKey -Name $RunRegName -ErrorAction SilentlyContinue
            Write-Ok "Removed autostart entry $RunRegKey\$RunRegName."
        }
    }
}

function Show-ComputeStatus {
    if (Test-Path -LiteralPath $InstallExe -PathType Leaf) {
        $ver = (& $InstallExe --version 2>$null | Out-String).Trim()
        Write-Ok "Binary: $InstallExe ($ver)"
    } else {
        Write-WarnMsg "Binary not installed at $InstallExe"
    }
    if (Test-Path -LiteralPath $ConfigPath -PathType Leaf) {
        Write-Ok "Config: $ConfigPath"
    } else {
        Write-WarnMsg "Config not found at $ConfigPath"
    }
    $procs = Get-ComputeAgentProcesses
    if ($procs.Count -gt 0) {
        $pids = ($procs | ForEach-Object { $_.Id }) -join ", "
        Write-Ok "Running PID(s): $pids"
    } else {
        Write-WarnMsg "Agent process is not running."
    }
    $runVal = (Get-ItemProperty -Path $RunRegKey -Name $RunRegName -ErrorAction SilentlyContinue).$RunRegName
    if ($runVal) {
        Write-Ok "Autostart: $runVal"
    } else {
        Write-WarnMsg "Autostart entry not registered."
    }
}

function Uninstall-ComputeAgent {
    Stop-ComputeAgentProcess
    Unregister-DesktopAutostart
    foreach ($candidate in @($InstallExe, "$InstallExe.old", "$InstallExe.bak", "$InstallExe.new")) {
        if (Test-Path -LiteralPath $candidate -PathType Leaf) {
            Remove-Item -LiteralPath $candidate -Force -ErrorAction SilentlyContinue
        }
    }
    if (-not $IsCustomConfig) {
        if (Test-Path -LiteralPath $ConfigPath -PathType Leaf) {
            Remove-Item -LiteralPath $ConfigPath -Force -ErrorAction SilentlyContinue
        }
        if ((Test-Path -LiteralPath $ConfigDir -PathType Container) -and (@(Get-ChildItem -LiteralPath $ConfigDir -Force).Count -eq 0)) {
            Remove-Item -LiteralPath $ConfigDir -Force -ErrorAction SilentlyContinue
        }
    } else {
        Write-Info "Preserving custom config path: $ConfigPath"
    }
    Write-Ok "InfoFlow compute agent uninstalled."
}

Test-ValidConfigPath $ConfigPath

if ($Status) {
    Show-ComputeStatus
    return
}

if ($Uninstall) {
    Uninstall-ComputeAgent
    return
}

# Only windows/amd64 is supported in Phase 1.
if (-not [System.Environment]::Is64BitOperatingSystem) {
    throw "Unsupported Windows architecture. Only 64-bit Windows (amd64) is supported."
}

if ($Upgrade) {
    if (-not [string]::IsNullOrWhiteSpace($LocalBinary)) {
        Install-LocalBinary $LocalBinary $InstallExe
    } else {
        if ([string]::IsNullOrWhiteSpace($MasterUrl)) {
            $MasterUrl = [string]$env:INFOFLOW_MASTER
        }
        if ([string]::IsNullOrWhiteSpace($MasterUrl) -and (Test-Path -LiteralPath $ConfigPath -PathType Leaf)) {
            $line = Get-Content -LiteralPath $ConfigPath | Where-Object { $_ -match '^master_url\s*=' } | Select-Object -First 1
            if ($line -match '"([^"]+)"') {
                $MasterUrl = $Matches[1]
            }
        }
        if ([string]::IsNullOrWhiteSpace($MasterUrl)) {
            $MasterUrl = $DefaultMasterUrl
        }
        $MasterUrl = $MasterUrl.TrimEnd('/')
        if ([string]::IsNullOrWhiteSpace($MasterUrl)) {
            throw "Could not determine master URL. Set `$env:INFOFLOW_MASTER or pass -MasterUrl."
        }
        Get-ComputeBinaryFromMaster $MasterUrl $InstallExe
    }
    Show-SmartScreenNotice
    $savedAuthForStart = $env:INFOFLOW_AUTH_CODE
    try {
        Remove-Item Env:INFOFLOW_AUTH_CODE -ErrorAction SilentlyContinue
        Start-Process -FilePath $InstallExe -ArgumentList @("run", "--config", "`"$ConfigPath`"") -WindowStyle Hidden
    } finally {
        if (-not [string]::IsNullOrEmpty($savedAuthForStart)) {
            $env:INFOFLOW_AUTH_CODE = $savedAuthForStart
        }
    }
    Write-Ok "Upgrade completed."
    return
}

# --- Guided / Non-Interactive Install Flow ---
if ([string]::IsNullOrWhiteSpace($MasterUrl)) {
    if (-not [string]::IsNullOrWhiteSpace($env:INFOFLOW_MASTER)) {
        $MasterUrl = $env:INFOFLOW_MASTER
    } elseif ($Yes -and -not [string]::IsNullOrWhiteSpace($DefaultMasterUrl)) {
        $MasterUrl = $DefaultMasterUrl
    } else {
        $prompt = if ($DefaultMasterUrl) { "Master URL [$DefaultMasterUrl]" } else { "Master URL" }
        $entered = Read-Host -Prompt $prompt
        $MasterUrl = if ([string]::IsNullOrWhiteSpace($entered)) { $DefaultMasterUrl } else { $entered }
    }
}
$MasterUrl = $MasterUrl.TrimEnd('/')
if ([string]::IsNullOrWhiteSpace($MasterUrl)) {
    throw "Master URL is required (`$env:INFOFLOW_MASTER or -MasterUrl)."
}
if (-not ($MasterUrl -match '^https?://')) {
    throw "Master URL must start with http:// or https://"
}

$authCode = [string]$env:INFOFLOW_AUTH_CODE
$promptedAuth = $false
if ([string]::IsNullOrWhiteSpace($authCode)) {
    if ($Yes) {
        throw "Authorization code is required via `$env:INFOFLOW_AUTH_CODE. Generate one in InfoFlow -> Nodes -> Auth Codes."
    }
    $authCode = Read-SecretFromPrompt "Master Authorization Code (starts with ifac_)"
    $promptedAuth = $true
}
if ([string]::IsNullOrWhiteSpace($authCode)) {
    throw "Authorization code cannot be empty."
}

$defaultName = if ($env:COMPUTERNAME) { $env:COMPUTERNAME } else { "windows-compute" }
if ([string]::IsNullOrWhiteSpace($NodeName)) {
    if (-not [string]::IsNullOrWhiteSpace($env:INFOFLOW_NODE_NAME)) {
        $NodeName = $env:INFOFLOW_NODE_NAME
    } elseif ($Yes) {
        $NodeName = $defaultName
    } else {
        $enteredName = Read-Host -Prompt "Compute Node Name [$defaultName]"
        $NodeName = if ([string]::IsNullOrWhiteSpace($enteredName)) { $defaultName } else { $enteredName }
    }
}

if (-not [string]::IsNullOrWhiteSpace($LocalBinary)) {
    Install-LocalBinary $LocalBinary $InstallExe
} else {
    Get-ComputeBinaryFromMaster $MasterUrl $InstallExe
}

Show-SmartScreenNotice

$preexistedConfig = Test-Path -LiteralPath $ConfigPath
if (-not (Test-Path -LiteralPath $ConfigDir -PathType Container)) {
    New-Item -ItemType Directory -Force -Path $ConfigDir | Out-Null
}

Write-Info "Binding compute node '$NodeName' to $MasterUrl..."
$prevAuthEnv = $env:INFOFLOW_AUTH_CODE
try {
    $env:INFOFLOW_AUTH_CODE = $authCode
    & $InstallExe enroll --master $MasterUrl --name $NodeName --config $ConfigPath | Out-Host
    if ($LASTEXITCODE -ne 0) {
        throw "Enrollment with master failed (exit code $LASTEXITCODE). Verify your authorization code is valid, unexpired, and unused."
    }
} finally {
    if ($promptedAuth -or [string]::IsNullOrEmpty($prevAuthEnv)) {
        Remove-Item Env:INFOFLOW_AUTH_CODE -ErrorAction SilentlyContinue
    } else {
        $env:INFOFLOW_AUTH_CODE = $prevAuthEnv
    }
    $authCode = $null
}

if ((-not $IsCustomConfig -or -not $preexistedConfig) -and (Test-Path -LiteralPath $ConfigPath -PathType Leaf)) {
    $currentSid = [System.Security.Principal.WindowsIdentity]::GetCurrent().User.Value
    & icacls $ConfigPath /inheritance:r /grant:r "*${currentSid}:(R,W)" | Out-Null
    if ($LASTEXITCODE -ne 0) {
        throw "Failed to restrict ACL on $ConfigPath (icacls exit code $LASTEXITCODE); refusing to continue with a token-bearing config that may be readable by other users."
    }
}
Write-Ok "Compute node bound and config saved at $ConfigPath."

if (-not $NoAutostart) {
    Register-DesktopAutostart $InstallExe $ConfigPath
}

Write-Info "Starting InfoFlow compute agent..."
$savedAuthForStart = $env:INFOFLOW_AUTH_CODE
try {
    Remove-Item Env:INFOFLOW_AUTH_CODE -ErrorAction SilentlyContinue
    Start-Process -FilePath $InstallExe -ArgumentList @("run", "--config", "`"$ConfigPath`"") -WindowStyle Hidden
} finally {
    if (-not [string]::IsNullOrEmpty($savedAuthForStart)) {
        $env:INFOFLOW_AUTH_CODE = $savedAuthForStart
    }
}

Write-Host ""
Write-Host "Compute agent installation complete!" -ForegroundColor Green
Write-Host "  Node name : $NodeName"
Write-Host "  Master    : $MasterUrl"
Write-Host "  Binary    : $InstallExe"
Write-Host "  Config    : $ConfigPath"
Write-Host "  Local GUI : http://127.0.0.1:19820"
Write-Host ""
