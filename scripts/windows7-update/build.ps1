[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$BaseDirectory,
    [Parameter(Mandatory)][string]$InnoUnp,
    [Parameter(Mandatory)][string]$CompilerPath,
    [ValidatePattern('^\d{4}\.\d{1,2}\.\d{1,2}$')][string]$Version = '2026.12.10',
    [ValidateSet('x86','x64')][string[]]$Architecture = @('x86','x64'),
    [string]$OutputDirectory,
    [string]$HelperDirectory
)

$ErrorActionPreference = 'Stop'
$repo = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '../..')).Path
$unpacker = (Get-Item -LiteralPath $InnoUnp).FullName
$compiler = Get-Item -LiteralPath $CompilerPath
$language = (Get-Item -LiteralPath (Join-Path $compiler.DirectoryName 'Languages/ChineseSimplified.isl')).FullName
if (!$OutputDirectory) { $OutputDirectory = Join-Path $repo 'dist/windows-online' }
if (!$HelperDirectory) { $HelperDirectory = Join-Path $repo 'dist/windows-online/helpers' }
$outDir = (New-Item -Force -ItemType Directory -Path $OutputDirectory).FullName
$hashes = @{
    x86 = 'e288bf10279c04b5e1345702797ca9c93b9abe786bdb3319e37566985c91fbf8'
    x64 = '564d615005d032cf42aee991fc3f39cd2d45e23a740f5d387865bd4c01dac505'
}

foreach ($arch in $Architecture) {
    $base = (Get-Item -LiteralPath (Join-Path $BaseDirectory "Linzhuo-windows7-SP1-$arch-preview-public-offline-setup.exe")).FullName
    if ((Get-FileHash -Algorithm SHA256 -LiteralPath $base).Hash -ne $hashes[$arch]) {
        throw "The Windows 7 $arch base does not match the published 0.9.5-r1 installer."
    }
    $helper = (Get-Item -LiteralPath (Join-Path $HelperDirectory "$arch/win7-update.exe")).FullName
    if ([Diagnostics.FileVersionInfo]::GetVersionInfo($helper).FileVersion -ne "$Version.0") {
        throw "Build the Windows 7 $arch updater with the release version $Version before packaging."
    }
    $reader = [IO.BinaryReader]::new([IO.File]::OpenRead($helper))
    try {
        $reader.BaseStream.Position = 0x3c
        $reader.BaseStream.Position = $reader.ReadUInt32()
        $expectedMachine = @{x86=0x14c; x64=0x8664}[$arch]
        if ($reader.ReadUInt32() -ne 0x4550 -or $reader.ReadUInt16() -ne $expectedMachine) {
            throw "The updater does not contain a Windows $arch executable."
        }
    } finally { $reader.Dispose() }
    $viewScript = (Get-Item -LiteralPath (Join-Path $PSScriptRoot 'viewer.js')).FullName
    $stage = (New-Item -ItemType Directory -Path (Join-Path $outDir ([guid]::NewGuid().ToString('N')))).FullName
    try {
        & $unpacker -x -b -a -q -y "-d$stage" $base '{app}\*' | Out-Null
        if ($LASTEXITCODE) { throw "Could not unpack the Windows 7 $arch application." }
        $app = (Get-Item -LiteralPath (Join-Path $stage '{app}')).FullName
        foreach ($name in 'Linzhuo.exe','linzhuo.ico','ffmpeg.exe','licenses/windows7-media-source.zip',
            'viewer/electron.exe','viewer/LICENSE','viewer/LICENSES.chromium.html','viewer/resources/app/package.json') {
            if (!(Test-Path -LiteralPath (Join-Path $app $name) -PathType Leaf)) {
                throw "Missing $name in the published Windows 7 $arch package."
            }
        }
        Copy-Item -LiteralPath $viewScript -Destination (Join-Path $app 'viewer/resources/app/viewer.js') -Force
        Copy-Item -LiteralPath $helper -Destination (Join-Path $app 'win7-update.exe')
        Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'README.txt') -Destination (Join-Path $app 'README.txt') -Force
        & $compiler.FullName /Qp "/O$stage" "/DArch=$arch" "/DPreviewVersion=$Version" "/DPackageDir=$app" "/DChineseMessages=$language" (Join-Path $PSScriptRoot 'setup.iss')
        if ($LASTEXITCODE) { throw "Could not build the Windows 7 $arch installer." }
        $name = "Linzhuo-$Version-win7-SP1-$arch-setup.exe"
        $target = Join-Path $outDir $name
        if ([IO.File]::Exists($target)) {
            [IO.File]::Replace((Join-Path $stage $name), $target, [NullString]::Value)
        } else {
            [IO.File]::Move((Join-Path $stage $name), $target)
        }
        Get-FileHash -Algorithm SHA256 -LiteralPath $target
    } finally {
        $resolved = (Resolve-Path -LiteralPath $stage).Path
        if ((Split-Path -Parent $resolved) -eq $outDir -and (Split-Path -Leaf $resolved) -match '^[0-9a-f]{32}$') {
            Remove-Item -LiteralPath $resolved -Recurse -Force
        }
    }
}
