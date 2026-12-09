#!/bin/bash
# Build on a Mac of the target architecture. With populated sources/ this
# script is entirely offline. All object files go under the supplied work dir.
set -euo pipefail
src=$1
work=$2
out=$3
mkdir -p "$src" "$work" "$out"
src=$(cd "$src" && pwd)
work=$(cd "$work" && pwd)
out=$(cd "$out" && pwd)
export MACOSX_DEPLOYMENT_TARGET=12.0
export LC_ALL=C
arch=$(uname -m)
case "$arch" in x86_64|arm64) ;; *) exit 2;; esac
jobs=$(sysctl -n hw.logicalcpu)
fetch() {
    local name=$1 url=$2 sum=$3
    if [ ! -f "$src/$name" ]; then
        curl --fail --location --retry 3 "$url" -o "$src/$name.part"
        mv "$src/$name.part" "$src/$name"
    fi
    printf '%s  %s\n' "$sum" "$src/$name" | shasum -a 256 --check
}
fetch FFmpeg-74e4393595.tar.gz https://codeload.github.com/FFmpeg/FFmpeg/tar.gz/74e4393595 5afdabf98fc1d7cbd7ce04ce4daa682aab837c51634b545eafc656af49039b7b
fetch x264-31e19f92.tar.gz https://codeload.github.com/mirror/x264/tar.gz/31e19f92f00c7003fa115047ce50978bc98c3a0d d053c9d86988d6bc78237ca5205865c5ddf99c98ef4cd9927eec8f6d388f6dd9
fetch opus-1.5.2.tar.gz https://downloads.xiph.org/releases/opus/opus-1.5.2.tar.gz 65c1d2f78b9f2fb20082c38cbe47c951ad5839345876e46941612ee87f9a7ce1
cd "$work"
mkdir -p x264 opus ffmpeg-src prefix
for pair in 'x264 x264-31e19f92.tar.gz' 'opus opus-1.5.2.tar.gz' 'ffmpeg-src FFmpeg-74e4393595.tar.gz'; do
    set -- $pair
    tar -xzf "$src/$2" -C "$1" --strip-components 1
done
prefix=$work/prefix
export CC=clang CXX=clang++
export CFLAGS="-O2 -mmacosx-version-min=12.0"
export LDFLAGS="-mmacosx-version-min=12.0"
unset PKG_CONFIG_PATH
export PKG_CONFIG_LIBDIR="$prefix/lib/pkgconfig"
(
    cd x264
    ./configure --prefix="$prefix" --disable-cli --enable-static --enable-pic --disable-opencl
    make -j"$jobs" && make install
)
(
    cd opus
    ./configure --prefix="$prefix" --disable-shared --enable-static --disable-doc --disable-extra-programs
    make -j"$jobs" && make install
)
cd ffmpeg-src
./configure --prefix="$prefix" --arch="$arch" --cc=clang --enable-static --disable-shared \
    --disable-autodetect --disable-doc --disable-debug --disable-everything \
    --disable-programs --enable-ffmpeg --pkg-config-flags=--static \
    --enable-gpl --enable-libx264 --enable-libopus --enable-avfoundation \
    --enable-videotoolbox --enable-audiotoolbox --enable-network \
    --enable-indev=avfoundation,lavfi \
    --enable-demuxer=wav,pcm_f32le,sdp,rtp,rawvideo,h264,ogg \
    --enable-muxer=rtp,pcm_f32le,null,h264,ogg,wav \
    --enable-protocol=file,pipe,udp,rtp \
    --enable-parser=h264,opus --enable-bsf=h264_mp4toannexb,extract_extradata \
    --enable-decoder=opus,libopus,rawvideo,pcm_f32le,pcm_s16le,pcm_s24le,pcm_s32le,wrapped_avframe,h264 \
    --enable-encoder=libx264,h264_videotoolbox,libopus,rawvideo,pcm_f32le,pcm_s16le,wrapped_avframe \
    --enable-filter=scale,format,setsar,aresample,aformat,testsrc2,sine,anull,null,buffer,buffersink,abuffer,abuffersink
make -j"$jobs" ffmpeg
install -m 755 ffmpeg "$out/ffmpeg"
strip -x "$out/ffmpeg"
codesign --force --sign - "$out/ffmpeg"
codesign --verify --strict "$out/ffmpeg"
"$out/ffmpeg" -version > "$out/BUILD.txt"
xcodebuild -version >> "$out/BUILD.txt"
xcrun --sdk macosx --show-sdk-version >> "$out/BUILD.txt"
otool -L "$out/ffmpeg" | tee -a "$out/BUILD.txt"
otool -L "$out/ffmpeg" | tail -n +2 | awk '$1 !~ "^/(usr/lib/|System/Library/)" { print "Non-system linkage:", $1; result=1 } END { exit result }'
vtool -show-build "$out/ffmpeg" | tee -a "$out/BUILD.txt"
vtool -show-build "$out/ffmpeg" | grep -Eq 'minos 12\.0([.]0)?$'
cp ffbuild/config.log "$out/CONFIG.txt"
"$out/ffmpeg" -hide_banner -encoders > "$work/encoders" 2>&1
for e in libopus libx264 h264_videotoolbox; do grep -w "$e" "$work/encoders"; done
"$out/ffmpeg" -hide_banner -devices > "$work/devices" 2>&1
grep -w avfoundation "$work/devices"
"$out/ffmpeg" -v error -f lavfi -i testsrc2=size=320x180:rate=15 -frames:v 15 -vf 'scale=160:90,format=yuv420p,setsar=1' -c:v libx264 -preset ultrafast -tune zerolatency -f h264 "$work/video.h264"
"$out/ffmpeg" -v error -i "$work/video.h264" -f null -
"$out/ffmpeg" -v error -f lavfi -i 'sine=frequency=1000:duration=1' -c:a libopus -ar 48000 -f ogg "$work/audio.ogg"
"$out/ffmpeg" -v error -i "$work/audio.ogg" -f f32le "$work/decoded.f32"
test -s "$work/decoded.f32"
"$out/ffmpeg" -v error -f lavfi -i 'sine=frequency=1000:duration=0.2' -ar 48000 -ac 2 -c:a libopus -application lowdelay -frame_duration 20 -rtpflags skip_rtcp -payload_type 111 -f rtp 'rtp://127.0.0.1:59991?pkt_size=1150'

