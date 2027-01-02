# 依赖、缓存和开发数据都放在 .dev/，不写到项目外。CI 可用环境变量覆盖。
# 下载和编译缓存由所有工作树共用，放在主目录的 .dev/；数据库等开发数据各用各的。
MAIN_DIR := $(or $(patsubst %/.git,%,$(filter %/.git,$(shell git rev-parse --path-format=absolute --git-common-dir 2>/dev/null))),$(CURDIR))
export GOPATH ?= $(MAIN_DIR)/.dev/go
export GOCACHE ?= $(MAIN_DIR)/.dev/go-build
export GOFLAGS ?= -modcacherw
export npm_config_cache ?= $(MAIN_DIR)/.dev/npm
export FOYER_POSTGRES_CACHE ?= $(MAIN_DIR)/.dev/postgres/cache

# ffprobe 从源码编译，也由所有工作树共用。
export FOYER_FFPROBE ?= $(MAIN_DIR)/.dev/ffprobe/ffprobe

GO_PACKAGES := ./cmd/... ./internal/... ./tools/... ./web github.com/Alumos/foyer/p115client-go/...

.PHONY: dev web build test check progress p115 test-movies classify

dev: web/node_modules $(FOYER_FFPROBE)
	go run ./tools/dev

web: web/node_modules
	npm --prefix web run build

build: web
	go build -o .dev/bin/foyer ./cmd/foyer

test: web/node_modules $(FOYER_FFPROBE)
	go test $(GO_PACKAGES)
	npm --prefix web test

check: web/node_modules
	test -z "$$(gofmt -l cmd internal p115client-go tools web/embed.go)"
	go vet $(GO_PACKAGES)
	npm --prefix web run typecheck
	npm --prefix web run lint

progress:
	go run ./tools/progress

# 用真实 115 账号验证接口和直链，可用 DIR=目录ID 指定从哪里找影片。
p115:
	go run ./tools/p115 $(DIR)

# 从 115 网盘找几个视频写进 make dev 的数据库，用来实测播放器，可用 DIR=目录ID 指定从哪里找。
test-movies:
	go run ./tools/testmovies $(DIR)

# 用 TMDb 真实资料核对匹配和分类规则，要先在网页里填好 TMDb 密钥。AI=1 时改为核对 AI 识别。
classify:
	go run ./tools/classify

$(FOYER_FFPROBE): tools/ffprobe/build.sh
	$< $(@D) $@

web/node_modules: web/package-lock.json
	npm --prefix web ci
	touch $@
