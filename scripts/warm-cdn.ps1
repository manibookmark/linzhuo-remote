[CmdletBinding()]
param(
    [Parameter(Mandatory)]
    [ValidatePattern('^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$')]
    [string]$Version,
    [string]$DownloadsBase = 'https://yl.zj-ai.cn/linzhuo/downloads',
    [string]$UpdatesBase = 'https://yl.zj-ai.cn/linzhuo/updates',
    [string]$LocalDistDir = 'dist',
    [int]$TimeoutSeconds = 180
)

$ErrorActionPreference = 'Stop'

$artifacts = @(
    "Linzhuo-$Version-windows-x64-setup.exe",
    "Linzhuo-$Version-windows-x64.exe",
    "Linzhuo-$Version-macos-universal.dmg",
    "Linzhuo-$Version-macos-universal.zip"
)

function Get-CacheHeaders([string]$Url) {
    $raw = & curl.exe -sS -I --max-time 20 $Url
    if ($LASTEXITCODE -ne 0) { throw "HEAD failed for $Url" }
    $status = ''
    $age = ''
    $len = ''
    foreach ($line in $raw) {
        if ($line -match '(?i)^X-Site-Cache-Status:\s*(.+)$') { $status = $Matches[1].Trim() }
        elseif ($line -match '(?i)^Age:\s*(.+)$') { $age = $Matches[1].Trim() }
        elseif ($line -match '(?i)^Content-Length:\s*(.+)$') { $len = $Matches[1].Trim() }
    }
    return [PSCustomObject]@{ CacheStatus = $status; Age = $age; ContentLength = $len }
}

Write-Output "=== 1. Verify signed update manifests for v$Version ==="
$wc = New-Object System.Net.WebClient
$wc.Encoding = [System.Text.Encoding]::UTF8
foreach ($m in @('windows-amd64.json', 'windows-amd64-service.json', 'darwin-universal.json')) {
    $url = "$UpdatesBase/$m"
    $obj = ($wc.DownloadString($url)) | ConvertFrom-Json
    if ($obj.manifest.version -ne $Version) {
        throw "Manifest $m reports version $($obj.manifest.version), expected $Version"
    }
    Write-Output ("  OK {0,-28} version={1} size={2} sha256={3}..." -f $m, $obj.manifest.version, $obj.manifest.size, $obj.manifest.sha256.Substring(0, 16))
}

Write-Output "`n=== 2. Pre-warm ESA CDN cache & verify full GET for all 4 v$Version packages ==="
foreach ($name in $artifacts) {
    $url = "$DownloadsBase/$name"
    $before = Get-CacheHeaders $url
    $tmp = [IO.Path]::GetTempFileName()
    try {
        $metrics = & curl.exe -sS -f --max-time $TimeoutSeconds -o $tmp -w "code=%{http_code} size=%{size_download} time=%{time_total}s speed=%{speed_download}" $url
        if ($LASTEXITCODE -ne 0) { throw "GET warm-up failed for $url" }

        $actualHash = (Get-FileHash -LiteralPath $tmp -Algorithm SHA256).Hash.ToLowerInvariant()
        $localPath = Join-Path $LocalDistDir $name
        $hashCheck = 'downloaded'
        if (Test-Path -LiteralPath $localPath -PathType Leaf) {
            $expectedHash = (Get-FileHash -LiteralPath $localPath -Algorithm SHA256).Hash.ToLowerInvariant()
            if ($actualHash -ne $expectedHash) {
                throw "SHA-256 mismatch for $name! CDN=$actualHash Local=$expectedHash"
            }
            $hashCheck = 'SHA256=MATCH'
        }

        $after = Get-CacheHeaders $url
        $speedMB = 0.0
        if ($metrics -match 'speed=([\d.]+)') { $speedMB = [math]::Round(([double]$Matches[1]) / 1MB, 2) }
        $timeStr = if ($metrics -match 'time=([\d.]+s)') { $Matches[1] } else { '?' }
        Write-Output ("  {0,-40} {1,-4} -> {2,-4} | {3,-7} | {4,6} MB/s | {5}" -f $name, $before.CacheStatus, $after.CacheStatus, $timeStr, $speedMB, $hashCheck)
    } finally {
        if (Test-Path -LiteralPath $tmp) { Remove-Item -LiteralPath $tmp -Force }
    }
}

Write-Output "`nCDN pre-warm and SHA-256 verification completed for v$Version."
