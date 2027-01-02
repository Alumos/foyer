#!/bin/sh
# 打印 ffprobe 镜像的标签：FFmpeg 版本加编译文件的校验和，文件一改标签就变。
set -eu
cd "$(dirname "$0")"
version=$(sed -n 's/^version=//p' build.sh)
sum=$(cat build.sh Dockerfile | (sha256sum 2>/dev/null || shasum -a 256) | cut -c1-12)
echo "$version-$sum"
