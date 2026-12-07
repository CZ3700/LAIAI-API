# 本地一键启动 LAIAI 前后端（Windows PowerShell 5.1+）
#   启动:  powershell -ExecutionPolicy Bypass -File scripts\dev-local.ps1
#   重编译后端后启动: ... -Rebuild
#   停止:  powershell -ExecutionPolicy Bypass -File scripts\dev-local.ps1 -Stop
# 依赖: Docker Desktop(PostgreSQL 容器 tkeapi-local-postgres)、Go、Node 20+
param(
    [switch]$Rebuild,
    [switch]$Stop,
    [switch]$Foreground,
    [string]$PgContainer = 'tkeapi-local-postgres',
    [int]$ApiPort = 18080,
    [int]$WebPort = 5175
)

$ErrorActionPreference = 'Stop'
$Root    = Split-Path -Parent $PSScriptRoot
$CoreDir = Join-Path $Root 'core'
$WebDir  = Join-Path $Root 'web-react'
$RunDir  = Join-Path $Root '.cache\dev-local'
$CoreExe    = Join-Path $RunDir 'laiai-core.exe'
$MigrateExe = Join-Path $RunDir 'laiai-migrate.exe'
$PidFile    = Join-Path $RunDir 'pids.json'
New-Item -ItemType Directory -Force -Path $RunDir | Out-Null

$EnvLocal = Join-Path $Root '.env.local'
if (Test-Path $EnvLocal) {
    Get-Content $EnvLocal | ForEach-Object {
        $line = $_.Trim()
        if ($line -and -not $line.StartsWith('#') -and $line -match '^([A-Za-z_][A-Za-z0-9_]*)=(.*)$') {
            $k = $Matches[1]
            $v = $Matches[2].Trim().Trim("'").Trim('"')
            if ([string]::IsNullOrEmpty([Environment]::GetEnvironmentVariable($k))) {
                [Environment]::SetEnvironmentVariable($k, $v)
            }
        }
    }
}

function Stop-Dev {
    if (Test-Path $PidFile) {
        $p = Get-Content $PidFile -Raw | ConvertFrom-Json
        foreach ($id in @($p.core, $p.web)) {
            if ($id) { Stop-Process -Id $id -Force -ErrorAction SilentlyContinue; & cmd.exe /c "taskkill /PID $id /T /F >nul 2>nul" }
        }
        if (Test-Path $PidFile) {
            Remove-Item $PidFile -Force -ErrorAction SilentlyContinue
        }
    }
    Write-Host '已停止前后端进程（PostgreSQL 容器保持运行）'
}

if ($Stop) { Stop-Dev; return }
if (Test-Path $PidFile) { Stop-Dev }

# 1. PostgreSQL（优先直连本地端口，不通时才尝试拉起 Docker 容器）
function Test-PgReady {
    $pgPort = 55433
    if ($env:LAIAI_DSN -match ':(\d+)/') {
        $pgPort = [int]$Matches[1]
    }
    try {
        $client = New-Object System.Net.Sockets.TcpClient
        $ar = $client.BeginConnect('127.0.0.1', $pgPort, $null, $null)
        if ($ar.AsyncWaitHandle.WaitOne(1500, $false) -and $client.Connected) {
            $client.EndConnect($ar) | Out-Null
            $client.Close()
            return $true
        }
        $client.Close()
    } catch { }
    return $false
}
function Test-Docker {
    $prev = $ErrorActionPreference; $ErrorActionPreference = 'Continue'
    try { & cmd.exe /c 'docker info >nul 2>nul'; return ($LASTEXITCODE -eq 0) }
    finally { $ErrorActionPreference = $prev }
}
if (-not (Test-PgReady)) {
    if (-not (Test-Docker)) {
        Write-Host '启动 Docker Desktop ...'
        Start-Process 'C:\Program Files\Docker\Docker\Docker Desktop.exe'
        $deadline = (Get-Date).AddMinutes(3)
        while (-not (Test-Docker)) {
            if ((Get-Date) -gt $deadline) { throw 'Docker 引擎 3 分钟内未就绪' }
            Start-Sleep -Seconds 3
        }
    }
    $ErrorActionPreference = 'Continue'
    $state = (& docker inspect -f '{{.State.Running}}' $PgContainer 2>$null)
    if ($state -ne 'true') {
        Write-Host "启动 PostgreSQL 容器 $PgContainer ..."
        & docker start $PgContainer | Out-Null
        if ($LASTEXITCODE -ne 0) { throw "容器 $PgContainer 不存在或无法启动" }
    }
    $deadline = (Get-Date).AddSeconds(60)
    while ((& docker exec $PgContainer pg_isready -U tokensapi 2>$null) -notmatch 'accepting') {
        if ((Get-Date) -gt $deadline) { throw 'PostgreSQL 60 秒内未就绪' }
        Start-Sleep -Seconds 2
    }
}

# 2. 后端（含自动迁移）
if ($Rebuild -or -not (Test-Path $CoreExe) -or -not (Test-Path $MigrateExe)) {
    Write-Host '编译后端 ...'
    $env:GOPROXY = 'https://goproxy.cn,direct'
    Push-Location $CoreDir
    try {
        & go build -tags=sonic -o $CoreExe ./cmd/core; if ($LASTEXITCODE -ne 0) { throw 'go build core 失败' }
        & go build -tags=sonic -o $MigrateExe ./cmd/migrate; if ($LASTEXITCODE -ne 0) { throw 'go build migrate 失败' }
    }
    finally { Pop-Location }
}
if (-not $env:LAIAI_LISTEN_ADDR)     { $env:LAIAI_LISTEN_ADDR     = "127.0.0.1:$ApiPort" }
if (-not $env:LAIAI_DSN)             { $env:LAIAI_DSN             = 'postgres://laiai:laiai@127.0.0.1:5432/laiai_v2_pg?sslmode=disable' }
if (-not $env:LAIAI_AUTH_SECRET)     { $env:LAIAI_AUTH_SECRET     = 'laiai-v2-dev-preview-auth-secret-key-2026' }
if (-not $env:LAIAI_DATA_KEYS)       { $env:LAIAI_DATA_KEYS       = 'k1:MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=' }
if (-not $env:LAIAI_DATA_KEY_ACTIVE) { $env:LAIAI_DATA_KEY_ACTIVE = 'k1' }
& $MigrateExe -dir (Join-Path $Root 'migrations'); if ($LASTEXITCODE -ne 0) { throw 'migrate 失败' }
$core = Start-Process -FilePath $CoreExe -WorkingDirectory $CoreDir -WindowStyle Hidden -PassThru `
    -RedirectStandardOutput (Join-Path $RunDir 'core.out.log') -RedirectStandardError (Join-Path $RunDir 'core.err.log')

# 3. 前端
if (-not (Test-Path (Join-Path $WebDir 'node_modules'))) {
    Write-Host '安装前端依赖 ...'
    Push-Location $WebDir; try { & npm.cmd install } finally { Pop-Location }
}
$env:VITE_API_TARGET = "http://127.0.0.1:$ApiPort"
$env:FRONTEND_PORT   = "$WebPort"
$web = Start-Process -FilePath 'npm.cmd' -ArgumentList 'run', 'dev' -WorkingDirectory $WebDir -WindowStyle Hidden -PassThru `
    -RedirectStandardOutput (Join-Path $RunDir 'web.out.log') -RedirectStandardError (Join-Path $RunDir 'web.err.log')

@{ core = $core.Id; web = $web.Id } | ConvertTo-Json | Set-Content $PidFile

# 4. 健康检查
$ok = $false
for ($i = 0; $i -lt 30 -and -not $ok; $i++) {
    Start-Sleep -Seconds 1
    try { $ok = (Invoke-RestMethod "http://127.0.0.1:$ApiPort/healthz" -TimeoutSec 2).status -eq 'ok' } catch { }
}
if (-not $ok) { Write-Warning "后端未就绪，查看 $RunDir\core.out.log / core.err.log" }

Write-Host ''
Write-Host "后端  : http://127.0.0.1:$ApiPort  (healthz: $ok)"
Write-Host "前端  : http://127.0.0.1:$WebPort  (或 http://localhost:$WebPort)"
Write-Host '管理员: admin@laiai.dev / Admin@123456'
Write-Host "日志  : $RunDir"
Write-Host '停止  : powershell -ExecutionPolicy Bypass -File scripts\dev-local.ps1 -Stop'

if ($Foreground) {
    Write-Host '前台模式：Ctrl+C 或关闭窗口即停止前后端'
    try { Wait-Process -Id $core.Id, $web.Id -ErrorAction SilentlyContinue }
    finally { Stop-Dev }
}
