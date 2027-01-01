# 依赖、缓存和开发数据都放在 .dev/，不写到项目外。CI 可用环境变量覆盖。
# 下载和编译缓存由所有工作树共用，放在主目录的 .dev/；数据库等开发数据各用各的。
MAIN_DIR := $(or $(patsubst %/.git,%,$(filter %/.git,$(shell git rev-parse --path-format=absolute --git-common-dir 2>/dev/null))),$(CURDIR))
export GOPATH ?= $(MAIN_DIR)/.dev/go
export GOCACHE ?= $(MAIN_DIR)/.dev/go-build
export GOFLAGS ?= -modcacherw
export npm_config_cache ?= $(MAIN_DIR)/.dev/npm
export FOYER_POSTGRES_CACHE ?= $(MAIN_DIR)/.dev/postgres/cache

GO_PACKAGES := ./cmd/... ./internal/... ./tools/... ./web

.PHONY: dev web build test check progress

dev: web/node_modules
	go run ./tools/dev

web: web/node_modules
	npm --prefix web run build

build: web
	go build -o .dev/bin/foyer ./cmd/foyer

test: web/node_modules
	go test $(GO_PACKAGES)
	npm --prefix web test

check: web/node_modules
	test -z "$$(gofmt -l cmd internal tools web/embed.go)"
	go vet $(GO_PACKAGES)
	npm --prefix web run typecheck
	npm --prefix web run lint

progress:
	go run ./tools/progress

web/node_modules: web/package-lock.json
	npm --prefix web ci
	touch $@
