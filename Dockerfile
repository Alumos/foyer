# 前端和 Go 都在构建机架构上编译，arm64 镜像不需要模拟器。
FROM --platform=$BUILDPLATFORM node:26-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
COPY p115client-go/ p115client-go/
RUN go mod download
COPY cmd/ cmd/
COPY internal/ internal/
COPY web/embed.go web/
COPY --from=web /src/web/dist web/dist
ARG TARGETOS TARGETARCH VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o /foyer ./cmd/foyer && mkdir /data

# 在构建机上用 zig 交叉编译，不需要模拟器。
FROM --platform=$BUILDPLATFORM alpine:3.24 AS ffprobe
RUN apk add --no-cache curl make xz zig
COPY tools/ffprobe/build.sh /
ARG TARGETARCH
RUN /build.sh /work /ffprobe $TARGETARCH && rm -rf /work

FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=ffprobe /ffprobe /ffprobe
COPY --from=build /foyer /foyer
# 新建的数据卷会沿用这个目录的属主，nonroot 才能写入。
COPY --from=build --chown=nonroot:nonroot /data /data
ENV FOYER_LISTEN_ADDR=0.0.0.0:8080 FOYER_DATA_DIR=/data FOYER_FFPROBE=/ffprobe
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=30s CMD ["/foyer", "healthcheck"]
ENTRYPOINT ["/foyer"]
