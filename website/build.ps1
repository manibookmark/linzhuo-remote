param(
    [string]$Output = 'dist/linzhuo-website'
)

$ErrorActionPreference = 'Stop'
$outputPath = [IO.Path]::GetFullPath($Output)
$brand = Join-Path $PSScriptRoot '../assets/brand'
$siteAssets = Join-Path $outputPath 'assets'
New-Item -ItemType Directory -Path $siteAssets -Force | Out-Null

# Subset only the site's characters to keep the open font fast on mobile.
$html = Join-Path $PSScriptRoot 'index.html'
$font = Join-Path $brand 'Yongle-SCCommon.ttf'
$woff2 = Join-Path $siteAssets 'Yongle-SCCommon.woff2'
& python -m fontTools.subset $font "--text-file=$html" '--unicodes=U+0020-007E' '--name-IDs=*' '--flavor=woff2' "--output-file=$woff2"
if ($LASTEXITCODE -ne 0) { throw 'Could not build the site font. Install Python packages fonttools and brotli.' }

$resizeImage = @'
from pathlib import Path
from PIL import Image
import sys

source, output = map(Path, sys.argv[1:])
for name, width in [('linzhuo-logo.png', 512), ('linzhuo-app-icon.png', 256)]:
    with Image.open(source / name) as image:
        image.thumbnail((width, width), Image.Resampling.LANCZOS)
        image.save(output / name, optimize=True)
'@
& python -c $resizeImage $brand $siteAssets
if ($LASTEXITCODE -ne 0) { throw 'Could not resize the site artwork. Install the Python package Pillow.' }

Copy-Item -LiteralPath $html, (Join-Path $PSScriptRoot 'styles.css') -Destination $outputPath
Copy-Item -LiteralPath (Join-Path $brand 'OFL-Yongle.txt') -Destination $siteAssets
Get-Item -LiteralPath (Join-Path $outputPath 'index.html')
