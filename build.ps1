$ErrorActionPreference = "Stop"

# legacy 分支产物名与 main 区分，避免同机部署时互相覆盖/混淆
$PROJECT_NAME = "fuzhan-legacy"
$PLATFORMS = @(
    "windows/amd64",
    "linux/amd64"
)

# legacy/go1.20 分支：产物需要兼容 Windows Server 2008 R2 / Windows 7，
# 因此锁定 Go 1.20 工具链（Go 1.21+ 的 runtime 依赖 bcryptprimitives.dll!ProcessPrng，旧系统上会在启动阶段崩溃）。
# 本地未安装时由 GOTOOLCHAIN 自动下载。
$TOOLCHAIN = "go1.20.14"

$rootDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$uiDir = Join-Path $rootDir "ui"
$binDir = Join-Path $rootDir "bin"

# 默认值
$VERSION = Get-Date -Format "yyyy.MM.dd"
$target = $null
$platformFilter = $null
$pack = $false

# 平台别名映射
$PLATFORM_ALIASES = @{
    "w" = @("windows/amd64")
    "l" = @("linux/amd64")
}

# 解析参数
$i = 0
while ($i -lt $args.Length) {
    $arg = $args[$i]
    if ($arg -eq "-v" -or $arg -eq "--version") {
        if ($i + 1 -lt $args.Length) {
            $VERSION = $args[$i + 1]
            $i += 2
        } else {
            Write-Host "Error: -v requires a version argument" -ForegroundColor Red
            exit 1
        }
    } elseif ($arg -eq "-v*") {
        # 支持 -v2025.12.10 格式
        $VERSION = $arg.Substring(2)
        $i += 1
    } elseif ($arg -eq "-p" -or $arg -eq "--pack") {
        $pack = $true
        $i += 1
    } elseif ($arg -eq "server") {
        $target = "server"
        # 检查下一个参数是否是平台
        if ($i + 1 -lt $args.Length) {
            $next = $args[$i + 1]
            if ($PLATFORM_ALIASES.ContainsKey($next)) {
                $platformFilter = $PLATFORM_ALIASES[$next]
                $i += 2
            } elseif ($next -eq "-v" -or $next -eq "--version" -or $next -eq "ui") {
                # 这些不是平台，跳过
                $i += 1
            } elseif ($next -match "^windows|^linux|^darwin|^macos|^mac|^win") {
                # 平台名称但没有匹配别名，尝试直接匹配
                $platformFilter = @($next)
                $i += 2
            } else {
                $i += 1
            }
        } else {
            $i += 1
        }
    } else {
        $target = $arg
        $i += 1
    }
}

# 构建前端；yarn 在 Windows 下是 yarn.cmd，PowerShell 中通过调用运算符 & 显式调用，
# 其作为原生命令失败时 $ErrorActionPreference 不会拦截，必须显式检查 $LASTEXITCODE，
# 非零立即中止（防止继续执行后端构建）
function Build-Frontend {
    Write-Host "=== Build Frontend ===" -ForegroundColor Cyan
    Push-Location $uiDir
    try {
        # 主应用构建（总会重建）
        & yarn.cmd build
        if ($LASTEXITCODE -ne 0) {
            Write-Host "Frontend build FAILED (exit code $LASTEXITCODE)" -ForegroundColor Red
            exit 1
        }
        # scalar 按需构建：产物缺失或任一源码比产物新时重新生成，
        # 避免改了 scalar 源码后仍复用旧产物（旧块内地址会导致文档页 404）
        $scalarFile = Join-Path $rootDir "server\scalar\scalar.html"
        $scalarSources = @(
            (Join-Path $uiDir "scalar.html"),
            (Join-Path $uiDir "scalar.vite.config.js"),
            (Join-Path $uiDir "src\scalar-entry.js"),
            (Join-Path $uiDir "package.json"),
            (Join-Path $uiDir "yarn.lock")
        ) | Where-Object { Test-Path $_ }

        $needScalar = -not (Test-Path $scalarFile)
        if (-not $needScalar) {
            $scalarTime = (Get-Item $scalarFile).LastWriteTimeUtc
            $needScalar = [bool]($scalarSources | Where-Object { (Get-Item $_).LastWriteTimeUtc -gt $scalarTime } | Select-Object -First 1)
        }
        if ($needScalar) {
            Write-Host "scalar 产物缺失或源码有更新，构建 scalar..." -ForegroundColor Yellow
            & yarn.cmd build:scalar
            if ($LASTEXITCODE -ne 0) {
                Write-Host "Scalar build FAILED (exit code $LASTEXITCODE)" -ForegroundColor Red
                exit 1
            }
        } else {
            Write-Host "scalar 产物已是最新，跳过 scalar 构建" -ForegroundColor Gray
        }
    } finally {
        Pop-Location
    }
    Write-Host "Frontend built to: $uiDir\..\server\web" -ForegroundColor Green
}

function Build-Platforms {
    param(
        [string[]]$Platforms,
        [switch]$Pack
    )

    foreach ($p in $Platforms) {
        $parts = $p -split "/"
        $OS = $parts[0]
        $ARCH = $parts[1]
        Write-Host "Building $OS $ARCH..." -NoNewline

        # 统一的可执行文件名
        $EXE_NAME = $PROJECT_NAME
        if ($OS -eq "windows") {
            $EXE_NAME = "$EXE_NAME.exe"
        }

        Push-Location (Join-Path $rootDir "server")
        try {
            $exitCode = -1
            $env:GOOS = $OS
            $env:GOARCH = $ARCH
            $env:GOTOOLCHAIN = $TOOLCHAIN
            go build -ldflags "-s -w -X fuzhan/internal/version.Version=$VERSION" -o "$binDir/$EXE_NAME" .
            $exitCode = $LASTEXITCODE
        } finally {
            Remove-Item Env:GOOS, Env:GOARCH, Env:GOTOOLCHAIN -ErrorAction SilentlyContinue
            Pop-Location
        }

        if ($exitCode -eq 0) {
            if ($Pack) {
                # 创建 zip 包
                $ZIP_NAME = "$PROJECT_NAME-$VERSION-$OS-$ARCH.zip"
                Compress-Archive -Path "$binDir/$EXE_NAME" -DestinationPath "$binDir/$ZIP_NAME" -Force
                Remove-Item "$binDir/$EXE_NAME" -Force
                Write-Host " OK ($ZIP_NAME)" -ForegroundColor Green
            } else {
                Write-Host " OK ($EXE_NAME)" -ForegroundColor Green
            }
        } else {
            Write-Host " FAIL" -ForegroundColor Red
            exit 1
        }
    }
}
if ($target -eq "ui") {
    Build-Frontend
    exit 0
}
elseif ($target -eq "server") {
    Write-Host "=== Build Backend ($VERSION) ===" -ForegroundColor Cyan
    if (Test-Path $binDir) { Remove-Item "$binDir\*" -Recurse -Force }
    New-Item -ItemType Directory -Force -Path $binDir | Out-Null

    $platformsToBuild = if ($platformFilter) { $platformFilter } else { $PLATFORMS }
    Build-Platforms -Platforms $platformsToBuild -Pack:$pack

    Write-Host ""
    Write-Host "=== Done ===" -ForegroundColor Cyan
    if ($pack) {
        Get-ChildItem $binDir -Filter "*.zip" | ForEach-Object { Write-Host "  $($_.Name) ($([math]::Round($_.Length/1MB, 1)) MB)" }
    } else {
        Get-ChildItem $binDir -File | ForEach-Object { Write-Host "  $($_.Name) ($([math]::Round($_.Length/1MB, 1)) MB)" }
    }
    exit 0
}
elseif ($target -ne $null -and $target -ne "") {
    Write-Host "Usage: .\build.ps1 [-v version] [-p] [ui|server [w|l|m]]" -ForegroundColor Yellow
    Write-Host "  -v, --version <version>: Specify version (default: current date)" -ForegroundColor Gray
    Write-Host "  -p, --pack: Create zip packages (default: only build binary)" -ForegroundColor Gray
    Write-Host "  ui: build frontend only" -ForegroundColor Gray
    Write-Host "  server [w|l|m]: build backend (default: all platforms)" -ForegroundColor Gray
    Write-Host "    w: Windows x64" -ForegroundColor Gray
    Write-Host "    l: Linux x64" -ForegroundColor Gray
    Write-Host "    m: macOS (已移除)" -ForegroundColor Gray
    exit 1
}

# 默认：先编译 ui 再编译 server（前端失败则在此中止）
Write-Host "=== Step 1: Build Frontend ===" -ForegroundColor Cyan
Build-Frontend

Write-Host ""
Write-Host "=== Step 2: Build Backend ($VERSION) ===" -ForegroundColor Cyan
if (Test-Path $binDir) { Remove-Item "$binDir\*" -Recurse -Force }
New-Item -ItemType Directory -Force -Path $binDir | Out-Null
Build-Platforms -Platforms $PLATFORMS -Pack:$pack

Write-Host ""
Write-Host "=== Build Complete ===" -ForegroundColor Cyan
if ($pack) {
    Get-ChildItem $binDir -Filter "*.zip" | ForEach-Object { Write-Host "  $($_.Name) ($([math]::Round($_.Length/1MB, 1)) MB)" }
} else {
    Get-ChildItem $binDir -File | ForEach-Object { Write-Host "  $($_.Name) ($([math]::Round($_.Length/1MB, 1)) MB)" }
}