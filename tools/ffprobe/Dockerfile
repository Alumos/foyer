# 只装 ffprobe 的镜像，给 Foyer 镜像和 CI 复制用，由 CI 编译并发布。
# 改了这个目录里的文件，要把根目录 Dockerfile 里的标签换成 tag.sh 打印的新标签。

# 在构建机上用 zig 交叉编译，不需要模拟器。
FROM --platform=$BUILDPLATFORM alpine:3.24 AS build
RUN apk add --no-cache curl make xz zig
COPY build.sh /
ARG TARGETARCH
RUN /build.sh /work /ffprobe $TARGETARCH && rm -rf /work

FROM scratch
LABEL org.opencontainers.image.source=https://github.com/Alumos/foyer
LABEL org.opencontainers.image.description="Foyer 用的 ffprobe，从 FFmpeg 官网源码编译"
COPY --from=build /ffprobe /ffprobe
ENTRYPOINT ["/ffprobe"]
