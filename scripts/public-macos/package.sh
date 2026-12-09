#!/bin/bash
set -euo pipefail
root=$(pwd)
inputs=$(cd "$1" && pwd)
mkdir -p "$2" "$3"
work=$(cd "$2" && pwd)
out=$(cd "$3" && pwd)
cd "$work"
version=0.9.5
base="Linzhuo-$version-macos-universal-public-offline"
mkdir -p application media/runtime media/licenses resources scripts source
curl --fail --location --retry 3 "https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-$version-macos-universal.zip" -o official.zip
echo '5a8e9a8d2c5362e8f238ac34142a29d7fdcd88c6980dc070a3c1a1c5fc6473ee  official.zip' | shasum -a 256 -c -
ditto -xk official.zip application
app=application/Linzhuo.app
codesign --verify --strict --deep "$app"
bundle=$(/usr/libexec/PlistBuddy -c 'Print CFBundleIdentifier' "$app/Contents/Info.plist")
test "$bundle" = cn.zj-ai.linzhuo
for arch in arm64 x86_64; do
    test "$(lipo -archs "$inputs/media-$arch/ffmpeg")" = "$arch"
    cp "$inputs/media-$arch/BUILD.txt" "source/BUILD-$arch.txt"
    cp "$inputs/media-$arch/CONFIG.txt" "source/CONFIG-$arch.txt"
done
lipo -create "$inputs/media-arm64/ffmpeg" "$inputs/media-x86_64/ffmpeg" -output media/runtime/ffmpeg
chmod 755 media/runtime/ffmpeg
codesign --verify --strict --all-architectures media/runtime/ffmpeg
cp "$inputs"/corresponding-sources/*.tar.gz source/
cp "$root"/scripts/public-macos/{build-media.sh,package.sh,README.md,postinstall} source/
cp "$root"/.github/workflows/public-macos-offline.yml source/
cp "$root"/LICENSE media/licenses/Linzhuo-MIT.txt
cp "$root"/THIRD-PARTY-NOTICES.txt "$root"/assets/brand/OFL-Yongle.txt media/licenses/
tar -xzOf source/FFmpeg-74e4393595.tar.gz FFmpeg-74e4393595/COPYING.GPLv2 > media/licenses/FFmpeg-GPLv2.txt
tar -xzOf source/x264-31e19f92.tar.gz x264-31e19f92f00c7003fa115047ce50978bc98c3a0d/COPYING > media/licenses/x264-COPYING.txt
tar -xzOf source/opus-1.5.2.tar.gz opus-1.5.2/COPYING > media/licenses/Opus-COPYING.txt
(cd source && shasum -a 256 *.tar.gz > SHA256SUMS.txt)
tar -czf "$out/$base-sources.tar.gz" -C source .
cp "$out/$base-sources.tar.gz" media/licenses/
cp "$root/scripts/public-macos/postinstall" scripts/
chmod 755 scripts/postinstall
pkgbuild --analyze --root application components.plist
python3 - <<'PY'
import plistlib
from pathlib import Path
p=Path('components.plist')
data=plistlib.loads(p.read_bytes())
for entry in data:
    entry['BundleIsRelocatable']=False
p.write_bytes(plistlib.dumps(data))
PY
pkgbuild --root application --identifier cn.zj-ai.linzhuo.app --version "$version" \
    --install-location /Applications --component-plist components.plist Application.pkg
pkgbuild --root media --identifier cn.zj-ai.linzhuo.media.public --version "$version" \
    --install-location '/Library/Application Support/Linzhuo' --scripts scripts Media.pkg
cat > resources/welcome.txt <<'WELCOME'
邻桌将在「应用程序」中安装，所有用户均可在局域网使用。此安装包包含 Intel 和 Apple 芯片的 FFmpeg、x264、Opus 及其对应源码。
若要让这台 Mac 接收主控端的麦克风输入，可另外从 Existential Audio 官网取得 BlackHole 2ch 安装器并复制到本机安装。
WELCOME
cat > Distribution.xml <<'XML'
<?xml version="1.0" encoding="utf-8"?>
<installer-gui-script minSpecVersion="2">
  <title>邻桌 Linzhuo 0.9.5 局域网离线版</title>
  <options customize="never" require-scripts="false" hostArchitectures="x86_64,arm64"/>
  <domains enable_anywhere="false" enable_currentUserHome="false" enable_localSystem="true"/>
  <volume-check><allowed-os-versions><os-version min="12.0"/></allowed-os-versions></volume-check>
  <welcome file="welcome.txt"/>
  <choices-outline><line choice="app"/><line choice="media"/></choices-outline>
  <choice id="app" visible="false"><pkg-ref id="cn.zj-ai.linzhuo.app"/></choice>
  <choice id="media" visible="false"><pkg-ref id="cn.zj-ai.linzhuo.media.public"/></choice>
  <pkg-ref id="cn.zj-ai.linzhuo.app" version="0.9.5">Application.pkg</pkg-ref>
  <pkg-ref id="cn.zj-ai.linzhuo.media.public" version="0.9.5">Media.pkg</pkg-ref>
</installer-gui-script>
XML
productbuild --distribution Distribution.xml --resources resources --package-path . "$out/$base.pkg"
pkgutil --expand "$out/$base.pkg" checked
test -f checked/Application.pkg/Payload && test -f checked/Media.pkg/Payload
sudo installer -pkg "$out/$base.pkg" -target / -verbose
codesign --verify --strict --deep /Applications/Linzhuo.app
diff -qr application/Linzhuo.app /Applications/Linzhuo.app
ff='/Library/Application Support/Linzhuo/runtime/ffmpeg'
"$ff" -v error -f lavfi -i testsrc2=size=160x90 -frames:v 3 -c:v libx264 -f h264 - > check.h264
test -s check.h264
test -x /opt/homebrew/bin/ffmpeg || test -x /usr/local/bin/ffmpeg
sudo installer -pkg "$out/$base.pkg" -target / > /dev/null
# Simulate the ordinary .app replacement and verify the system-wide runtime.
sudo mv /Applications/Linzhuo.app /Applications/Linzhuo.app.prior
sudo ditto application/Linzhuo.app /Applications/Linzhuo.app
codesign --verify --strict --deep /Applications/Linzhuo.app
cmp "$ff" media/runtime/ffmpeg
cmp "/Library/Application Support/Linzhuo/licenses/$base-sources.tar.gz" "$out/$base-sources.tar.gz"
(cd "$out" && shasum -a 256 "$base.pkg" "$base-sources.tar.gz" > SHA256SUMS.txt)

