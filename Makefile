# 沉星（SunkenStar）的常用命令。

BINARY  := sunkenstar
# 只有正好在版本 tag 上才用 tag 当版本号，其余都是 dev（站标保持"蛰伏"）
VERSION ?= $(shell git describe --tags --exact-match 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE    ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
# 在线升级用的公钥和更新源，从环境变量取（见 README 的"发版"一节）；留空时编出来的程序不检查更新
SUNKENSTAR_UPDATE_PUBKEY ?=
SUNKENSTAR_UPDATE_FEED   ?=
LDFLAGS := -s -w \
	-X sunkenstar/internal/version.Version=$(VERSION) \
	-X sunkenstar/internal/version.Commit=$(COMMIT) \
	-X sunkenstar/internal/version.Date=$(DATE) \
	-X sunkenstar/internal/update.PublicKey=$(SUNKENSTAR_UPDATE_PUBKEY) \
	-X sunkenstar/internal/update.DefaultFeed=$(SUNKENSTAR_UPDATE_FEED)

.PHONY: all generate notices build test test-pg test-browser vet run seed docker keygen clean

all: generate vet test build

## generate：重新生成 templ 模板、Ent 代码和繁体文案（改了 *.templ、ent/schema 或 messages.go 之后运行）
generate:
	go tool templ generate -path internal
	go generate ./internal/ent
	go run ./tools/zhtw

## notices：重新生成第三方组件的许可证清单（升级、增减依赖以后运行）
notices:
	go run ./tools/notices

## build：编译成单个程序文件
build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $(BINARY) ./cmd/sunkenstar

## test：在 SQLite 上跑测试
test:
	go test ./...

## test-pg：同时在 PostgreSQL 上跑（测试库会被清空，请用专门的库）
test-pg:
	@test -n "$$SUNKENSTAR_TEST_PG_DSN" || { echo "请先设置 SUNKENSTAR_TEST_PG_DSN，例如 postgres://user:pass@127.0.0.1:5432/sunkenstar_test?sslmode=disable"; exit 1; }
	go test -count=1 ./...

## test-browser：真的开一个论坛，用浏览器走一遍（要 Node 20 以上，第一次会下载一个 Chromium）
test-browser:
	cd e2e && npm ci && npx playwright install chromium && npx playwright test --project=chromium

vet:
	go vet ./...

## run：本地启动，数据放在 ./data
run: build
	./$(BINARY) serve

## seed：写入演示数据（只能在空库上运行）
seed: build
	./$(BINARY) seed

## docker：构建 Docker 镜像
docker:
	docker build --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) --build-arg DATE=$(DATE) \
		--build-arg SUNKENSTAR_UPDATE_PUBKEY=$(SUNKENSTAR_UPDATE_PUBKEY) --build-arg SUNKENSTAR_UPDATE_FEED=$(SUNKENSTAR_UPDATE_FEED) \
		-t sunkenstar:$(VERSION) .

## keygen：生成在线升级的签名密钥（只需要一次，私钥自己保管好）
keygen:
	go run ./tools/release keygen

clean:
	rm -rf $(BINARY) dist/
