[CmdletBinding()]
param(
    [Parameter(Mandatory)]
    [ValidatePattern('^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$')]
    [string]$Version,
    [Parameter(Mandatory)]
    [string]$PackageDir,
    [string]$OutputDirectory = 'dist',
    [string]$CompilerPath = ''
)

$ErrorActionPreference = 'Stop'
$repo = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..')).Path
$package = (Resolve-Path -LiteralPath $PackageDir).Path
$app = Get-Item -LiteralPath (Join-Path $package 'Linzhuo.exe')
$versionInfo = $app.VersionInfo
$appVersion = "$($versionInfo.FileMajorPart).$($versionInfo.FileMinorPart).$($versionInfo.FileBuildPart)"
if ($appVersion -ne $Version) { throw "Linzhuo.exe reports $appVersion, expected $Version. Build the Windows app first." }

$toolCache = Join-Path $repo 'dist/tools/innosetup-6.7.4'
if (!$CompilerPath) {
    $candidates = @(
        (Join-Path $toolCache 'compiler/ISCC.exe'),
        (Get-Command ISCC.exe -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1 -ExpandProperty Source),
        "${env:ProgramFiles(x86)}/Inno Setup 6/ISCC.exe",
        "$env:LOCALAPPDATA/Programs/Inno Setup 6/ISCC.exe"
    )
    $CompilerPath = $candidates | Where-Object { $_ -and (Test-Path -LiteralPath $_ -PathType Leaf) } | Select-Object -First 1
    if (!$CompilerPath) { throw 'Install Inno Setup 6.7.4 from https://jrsoftware.org/inno-setup/downloads or pass its ISCC.exe path with -CompilerPath.' }
}
$compiler = (Resolve-Path -LiteralPath $CompilerPath).Path

$language = Join-Path (Split-Path -LiteralPath $compiler) 'Languages/ChineseSimplified.isl'
if (!(Test-Path -LiteralPath $language -PathType Leaf)) {
    New-Item -ItemType Directory -Path $toolCache -Force | Out-Null
    $language = Join-Path $toolCache 'ChineseSimplified.isl'
    if (!(Test-Path -LiteralPath $language -PathType Leaf)) {
        $download = Join-Path $toolCache ('.ChineseSimplified-' + [guid]::NewGuid().ToString('N') + '.part')
        try {
            $url = 'https://raw.githubusercontent.com/jrsoftware/issrc/is-6_7_4/Files/Languages/Unofficial/ChineseSimplified.isl'
            Invoke-WebRequest -Uri $url -OutFile $download -TimeoutSec 30
            if ((Get-FileHash -LiteralPath $download -Algorithm SHA256).Hash -ne '7D544B9BB1D142CFA11F2E5D3CC8ABE2E55F8E066C5124E3772675AA236E1278') {
                throw 'The Inno Setup Chinese translation does not match the pinned release.'
            }
            Move-Item -LiteralPath $download -Destination $language -Force
        } finally {
            if (Test-Path -LiteralPath $download) { Remove-Item -LiteralPath $download }
        }
    }
}

$output = (New-Item -ItemType Directory -Path $OutputDirectory -Force).FullName
$script = Join-Path $PSScriptRoot 'linzhuo-setup.iss'
& $compiler "/O$output" "/DAppVersion=$Version" "/DPackageDir=$package" "/DChineseMessages=$language" $script
if ($LASTEXITCODE -ne 0) { throw 'Building the Linzhuo installer failed.' }
Get-Item -LiteralPath (Join-Path $output "Linzhuo-$Version-windows-x64-setup.exe")
