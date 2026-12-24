# Makefile 使用文档
# https://www.gnu.org/software/make/manual/html_node/index.html

# include .envrc
SHELL = /bin/bash

# ==================================================================================== #
# HELPERS
# ==================================================================================== #

## help: print this help message
help:
	@echo 'Usage:'
	@sed -n 's/^##//p' ${MAKEFILE_LIST} | column -t -s ':' |  sed -e 's/^/ /'

.PHONY: confirm
confirm:
	@echo -n 'Are you sure? [y/n] ' && read ans && [ $${ans:-N} = y ]

.PHONY: title
title:
	@echo -e "\033[34m$(content)\033[0m"

# ==================================================================================== #
# DEVELOPMENT
# ==================================================================================== #

## init: 安装开发环境
init:
	go install github.com/google/wire/cmd/wire@latest
	go install github.com/rakyll/hey@latest
	go install mvdan.cc/gofumpt@latest

## wire: 生成依赖注入代码
wire:
	go mod tidy
	go get github.com/google/wire/cmd/wire@latest
	go generate ./...
	go mod tidy

## local/up: 更新本机 Docker Desktop 测试站点的应用并验证 HTTP 和 SIP UDP
## local/check: 只读检查本机应用和宿主机 SIP UDP 转发
## local/recover: 检查本机应用，SIP UDP 连续失败时最多延迟重启一次
.PHONY: local/up local/check local/recover
local/up local/check local/recover:
	python3 scripts/local-app.py $(@F)

## expva/http: 监听本机请求指标，需启用诊断并设置 VISIONNEXUS_ADMIN_TOKEN
## expva/db: 监听本机数据库状态，需设置 VISIONNEXUS_ADMIN_TOKEN
HTTP_PORT ?= 15123
.PHONY: expva/http expva/db
expva/http: endpoint = debug/vars
expva/db: endpoint = admin/database/status
expva/http expva/db:
	@set -e; : "$${VISIONNEXUS_ADMIN_TOKEN:?请先设置管理员令牌}"; \
	while true; do \
		printf 'Authorization: Bearer %s\n' "$$VISIONNEXUS_ADMIN_TOKEN" | \
			curl --fail --silent --show-error --noproxy '*' --header @- 'http://127.0.0.1:$(HTTP_PORT)/$(endpoint)'; \
		echo; sleep $(if $(filter expva/db,$@),5,1); \
	done

# 发起 100 次请求，每次并发 50
# hey -n 100 -c 50 http://localhost:15123/health

# ==================================================================================== #
# QUALITY CONTROL
# ==================================================================================== #

## audit: 检查代码依赖/格式化/测试
.PHONY: audit
audit:
	@make title content='Formatting code...'
	gofumpt -l -w .
	@make title content='Vetting code...'
	go vet ./...
	@make title content='Running tests...'
	go test -race -vet=off ./...

## vendor: 整理并下载依赖
.PHONY: vendor
vendor:
	@make title content='Tidying and verifying module dependencies...'
	go mod tidy && go mod verify
	@make title content='Vendoring dependencies...'
	go mod vendor

# ==================================================================================== #
# VERSION
# ==================================================================================== #

# 与正式部署脚本共用 VERSION，仍允许 make VERSION=... 显式指定构建版本。
VERSION := $(strip $(shell cat VERSION))

# Get the current module name
MODULE_NAME := visionnexus
# Get the latest commit hash and date
HASH_AND_DATE := $(shell git log -n1 --pretty=format:"%h-%cd" --date=format:%y%m%d 2>/dev/null || echo local)
BRANCH := $(shell git symbolic-ref --short -q HEAD 2>/dev/null || echo detached)

## info: 查看构建版本相关信息
.PHONY: info
info:
	@echo "dir: $(MODULE_NAME)"
	@echo "version: $(VERSION)"
	@echo "branch $(BRANCH)"
	@echo "hash: $(HASH_AND_DATE)"
	@echo "support $$(go tool dist list | grep amd64 | grep linux)"


# ==================================================================================== #
# BUILD
# ==================================================================================== #

BUILD_DIR_ROOT := ./build
GOOS = $(shell go env GOOS)
GOARCH = $(shell go env GOARCH)
IMAGE_REPO ?= ghcr.io/icedeng/visionnexus
IMAGE_NAME ?= $(IMAGE_REPO):latest
ADMIN_UI_DIR := ./admin-ui
ADMIN_UI_DIST := $(BUILD_DIR_ROOT)/admin-ui

## build/clean: 清理构建缓存目录
.PHONY: build/clean
build/clean:
	@rm -rf $(BUILD_DIR_ROOT)/*

## build/admin-ui: 构建正式管理端静态资源
.PHONY: build/admin-ui
build/admin-ui:
	pnpm --dir $(ADMIN_UI_DIR) install --frozen-lockfile
	pnpm --dir $(ADMIN_UI_DIR) build
	@rm -rf $(ADMIN_UI_DIST)
	@mkdir -p $(BUILD_DIR_ROOT)
	@cp -R $(ADMIN_UI_DIR)/dist $(ADMIN_UI_DIST)

## build/local: 构建本地应用
.PHONY: build/local
build/local: build/admin-ui
	@$(MAKE) build/package GOOS=$(GOOS) GOARCH=$(GOARCH)

.PHONY: build/package
build/package:
	$(eval dir := $(BUILD_DIR_ROOT)/$(GOOS)_$(GOARCH))
	@test -s "$(ADMIN_UI_DIST)/index.html" || { echo '请先执行 make build/admin-ui'; exit 1; }
	@echo 'Building $(VERSION) $(dir)...'
	@rm -rf $(dir)
	@CGO_ENABLED=0 GOOS=$(GOOS) GOARCH=$(GOARCH) go build \
		-trimpath \
		-ldflags="-s -w \
			-X main.buildVersion=$(VERSION) \
			-X main.gitBranch=$(BRANCH) \
			-X main.gitHash=$(HASH_AND_DATE) \
			-X main.releaseStamp=VISIONNEXUS_BUILD_V1[$(VERSION)@$(HASH_AND_DATE)] \
			-X main.buildTime=$(shell date +%s) \
			-X main.release=true \
			" -o=$(dir)/visionnexus$(if $(filter windows,$(GOOS)),.exe) ./main.go
	@cp -R $(ADMIN_UI_DIST) $(dir)/www
	@cp LICENSE NOTICE.md THIRD_PARTY_NOTICES.md $(dir)/
	@mkdir -p $(dir)/third_party/licenses
	@cp third_party/licenses/*.txt $(dir)/third_party/licenses/
	@echo '>>> OK'

## build/linux: 构建 linux 应用
.PHONY: build/linux build/linux/amd64 build/linux/arm64
build/linux: build/linux/amd64 build/linux/arm64
build/linux/amd64 build/linux/arm64: build/admin-ui
	@$(MAKE) build/package GOOS=linux GOARCH=$(@F)
	@upx $(BUILD_DIR_ROOT)/linux_$(@F)/visionnexus

## build/windows: 构建 windows 应用
.PHONY: build/windows
build/windows: build/admin-ui
	@$(MAKE) build/package GOOS=windows GOARCH=amd64

.PHONY: docker/build docker/save docker/push docker/build/test docker/build/zlm docker/publish docker/build/visionnexus
docker/build: build/linux
	@docker build --build-arg VERSION=$(VERSION) --force-rm=true --push --platform linux/amd64,linux/arm64 -t $(IMAGE_REPO):standalone -f Dockerfile .

docker/save:
	@docker save -o $(MODULE_NAME).tar $(IMAGE_NAME)

docker/push:
	@docker push $(IMAGE_NAME)

docker/build/test: build/linux
	@docker build --build-arg VERSION=$(VERSION) --force-rm=true -t $(IMAGE_NAME) -f Dockerfile_zlm .

# VisionNexus 与 ZLMediaKit 融合镜像
docker/build/zlm: build/linux
	@docker build --build-arg VERSION=$(VERSION) --force-rm=true --push --platform linux/amd64,linux/arm64 -t $(IMAGE_NAME) -t $(IMAGE_REPO):zlm -f Dockerfile_zlm .


docker/publish: docker/build/zlm

# 兼容旧的独立镜像构建入口。
docker/build/visionnexus: docker/build


# ==================================================================================== #
# PRODUCTION
# ==================================================================================== #

PRODUCTION_HOST = remoteHost

## release/push: 发布产品到服务器，仅上传文件
# 中小项目可以引入 CI/CD，也可以通过命令快速发布到测试服务器上。
release/push:
	@scp -r build/linux_amd64/visionnexus build/linux_amd64/www \
		build/linux_amd64/LICENSE build/linux_amd64/NOTICE.md build/linux_amd64/THIRD_PARTY_NOTICES.md \
		build/linux_amd64/third_party $(PRODUCTION_HOST):/home/app/$(MODULE_NAME)
	@echo "push Successed"


# VisionNexus 与 ZLMediaKit 融合镜像（本地导出 tar，支持 amd64/arm64）
# build/package 已按架构清理输出，导出须等二进制生成后才能开始。
.PHONY: docker/build/zlm_tar/linux docker/build/zlm_tar/linux_amd64 docker/build/zlm_tar/linux_arm64
.PHONY: docker/build/zlm_tar/amd64 docker/build/zlm_tar/arm64
docker/build/zlm_tar/linux: docker/build/zlm_tar/amd64 docker/build/zlm_tar/arm64
docker/build/zlm_tar/linux_amd64: docker/build/zlm_tar/amd64
docker/build/zlm_tar/linux_arm64: docker/build/zlm_tar/arm64

docker/build/zlm_tar/amd64: build/linux/amd64
	@docker buildx build --build-arg VERSION=$(VERSION) --platform linux/amd64 --output type=docker,dest=./build/visionnexus-amd64.tar -t visionnexus:amd64 -f Dockerfile_zlm .

docker/build/zlm_tar/arm64: build/linux/arm64
	@docker buildx build --build-arg VERSION=$(VERSION) --platform linux/arm64 --output type=docker,dest=./build/visionnexus-arm64.tar -t visionnexus:arm64 -f Dockerfile_zlm .

# 上传到服务器
# scp visionnexus-arm64.tar <user>@<server>:/home/app/<dir>/
# 服务器上
# docker load -i /home/app/<dir>/visionnexus-amd64.tar
# docker load -i /home/app/<dir>/visionnexus-arm64.tar
# docker run --rm -it visionnexus:amd64   # 或 visionnexus:arm64

# 公网接入网关独立构建；A 继续使用原有构建和发布目标。
.PHONY: build/access-gateway check/access-gateway-boundaries
build/access-gateway:
	@bash extensions/accessgateway/scripts/build-gateway.sh

check/access-gateway-boundaries:
	@bash extensions/accessgateway/scripts/check-boundaries.sh
