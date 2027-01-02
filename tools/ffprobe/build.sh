#!/bin/sh
# 从 FFmpeg 官网的源码编译 ffprobe，开发环境和镜像共用。
#
# 用法：build.sh 工作目录 输出文件 [架构]
# 写了架构（amd64、arm64）时，用 zig 编出不依赖动态库的 Linux 程序；不写就给本机用。
set -eu

version=9.1
sha256=1a4d394ae63d190a526cd052eb4415c156b5c5e2df37efab41a7de0b8fde2433

mkdir -p "$1" "$(dirname "$2")"
work=$(cd "$1" && pwd)
out=$(cd "$(dirname "$2")" && pwd)/$(basename "$2")
arch=${3:-}

archive=$work/ffmpeg-$version.tar.xz
if [ ! -f "$archive" ]; then
	curl -fsSL --retry 3 -o "$archive.part" "https://ffmpeg.org/releases/ffmpeg-$version.tar.xz"
	mv "$archive.part" "$archive"
fi
actual=$( (sha256sum "$archive" 2>/dev/null || shasum -a 256 "$archive") | cut -d' ' -f1)
if [ "$actual" != "$sha256" ]; then
	rm -f "$archive"
	echo "FFmpeg 源码的校验和不对" >&2
	exit 1
fi
source=$work/ffmpeg-$version
if [ ! -d "$source" ]; then
	mkdir -p "$work/unpack"
	tar -xJf "$archive" -C "$work/unpack"
	mv "$work/unpack/ffmpeg-$version" "$source"
fi

# 只读信息，不需要编码、滤镜和硬件加速。保留全部解码器和封装格式，免得漏掉少见的影片。
# 内容由 Foyer 经本机 HTTP 地址提供，所以也不需要 TLS。
set -- --disable-autodetect --disable-programs --enable-ffprobe --disable-doc --disable-debug --disable-asm \
	--disable-avdevice --disable-avfilter --disable-swscale --disable-swresample \
	--disable-encoders --disable-muxers --disable-hwaccels --disable-bsfs \
	--disable-protocols --enable-protocol=http,tcp
case $arch in
amd64) target=x86_64 ;;
arm64) target=aarch64 ;;
*) target= ;;
esac
if [ -n "$target" ]; then
	set -- "$@" --enable-cross-compile --target-os=linux --arch="$target" --pkg-config=false \
		--cc="zig cc -target $target-linux-musl" --host-cc="zig cc" --ar="zig ar" --ranlib="zig ranlib" --nm=false \
		--disable-stripping --extra-ldflags="-static -s"
fi

build=$work/build-${arch:-native}
mkdir -p "$build"
cd "$build"
"$source/configure" "$@" >configure.log 2>&1 || { tail -20 configure.log >&2; exit 1; }
make -j"$(nproc 2>/dev/null || getconf _NPROCESSORS_ONLN)" ffprobe >make.log 2>&1 || { tail -30 make.log >&2; exit 1; }
cp ffprobe "$out"
chmod 755 "$out"
rm -rf "$build" "$source" "$work/unpack"
