[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$Win7Go,
    [Parameter(Mandatory)][ValidatePattern('^\d+\.\d+\.\d+$')][string]$Version,
    [Parameter(Mandatory)][string]$PublicKey,
    [string]$OutputDirectory = 'dist/windows-online/helpers'
)

$ErrorActionPreference = 'Stop'
if ([Convert]::FromBase64String($PublicKey).Length -ne 32) { throw 'Expected the base64 Ed25519 public key.' }
$compiler = (Resolve-Path -LiteralPath $Win7Go).Path
$repo = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '../..')).Path
$output = [IO.Path]::GetFullPath($OutputDirectory)
$work = (New-Item -ItemType Directory -Force -Path (Join-Path $output ([guid]::NewGuid().ToString('N')))).FullName
$package = Join-Path $repo 'cmd/linzhuo-win7-update'
$owned = @()
$environment = @{
    GOROOT = (Split-Path (Split-Path $compiler -Parent) -Parent)
    GOOS = 'windows'
    GOARCH = 'amd64'
    GO386 = 'sse2'
    GOAMD64 = 'v1'
    CGO_ENABLED = '0'
    GOENV = 'off'
    GOFLAGS = ''
    GOWORK = 'off'
    GOTOOLCHAIN = 'local'
}
$saved = @{}
try {
    # A 32-bit program with "update" in its filename otherwise trips Windows
    # installer detection and cannot run from a standard user's desktop.
    $prefix = Join-Path $work 'rsrc'
    & go run github.com/tc-hib/go-winres@v0.3.3 simply --arch amd64,386 --out $prefix --manifest cli --icon (Join-Path $repo 'assets/brand/linzhuo.ico') --file-version "$Version.0" --product-version "$Version.0" --file-description '邻桌 Windows 7 更新程序' --original-filename 'win7-update.exe'
    if ($LASTEXITCODE) { throw 'Could not build the asInvoker application manifests.' }
    foreach ($machine in '386','amd64') {
        $resource = "rsrc_windows_${machine}.syso"
        $destination = Join-Path $package $resource
        [IO.File]::Copy((Join-Path $work $resource), $destination, $false)
        $owned += $destination
    }
    foreach ($name in $environment.Keys) {
        $saved[$name] = [Environment]::GetEnvironmentVariable($name, 'Process')
        [Environment]::SetEnvironmentVariable($name, $environment[$name], 'Process')
    }
    $flags = "-s -w -X lanremote/internal/update.BuildVersion=$Version -X lanremote/internal/update.PublicKey=$PublicKey"
    foreach ($arch in 'x64','x86') {
        $env:GOARCH = @{x64='amd64'; x86='386'}[$arch]
        $target = (New-Item -Force -ItemType Directory -Path (Join-Path $output $arch)).FullName
        & $compiler -C $repo build -mod=readonly -trimpath -buildvcs=false -ldflags $flags -o (Join-Path $target 'win7-update.exe') ./cmd/linzhuo-win7-update
        if ($LASTEXITCODE) { throw "Windows 7 $arch updater build failed." }
    }
} finally {
    foreach ($resource in $owned) { [IO.File]::Delete($resource) }
    foreach ($name in $saved.Keys) {
        [Environment]::SetEnvironmentVariable($name, $saved[$name], 'Process')
    }
    $resolved = (Resolve-Path -LiteralPath $work).Path
    if ((Split-Path -Parent $resolved) -eq $output -and (Split-Path -Leaf $resolved) -match '^[0-9a-f]{32}$') {
        Remove-Item -LiteralPath $resolved -Recurse -Force
    }
}
