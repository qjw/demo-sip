NAT_DIR := $(patsubst %/,%,$(dir $(lastword $(MAKEFILE_LIST))))
COMPOSE_FILE := $(NAT_DIR)/docker-commpose.yml
DOCKERFILE := $(NAT_DIR)/Dockerfile
BUILD_DIR := $(NAT_DIR)/build

ICE_IMAGE ?= ccr.ccs.tencentyun.com/kingqiu/ice-nat:trixie
COMPOSE := ICE_IMAGE=$(ICE_IMAGE) docker compose -f $(COMPOSE_FILE)

SHELL1_SVC ?= peer-a
SHELL2_SVC ?= peer-b
SHELL3_SVC ?= stun-server
SHELL_BIN ?= bash

.PHONY: build build-docker up down shell1 shell2 shell3 ps logs

## 编译 cmd/stun 与 cmd/server 到 build/
build:
	@mkdir -p $(BUILD_DIR)
	go build -o $(BUILD_DIR)/stun ./$(NAT_DIR)/cmd/stun
	go build -o $(BUILD_DIR)/ice ./$(NAT_DIR)/cmd/ice

## 构建新镜像
build-docker:
	docker build -t $(ICE_IMAGE) -f $(DOCKERFILE) $(NAT_DIR)

## 启动双 NAT Docker 环境（先确保已 build 或镜像存在）
up:
	$(COMPOSE) up -d --remove-orphans

## 停止并清理所有容器、网络与卷
down:
	$(COMPOSE) down -v --remove-orphans || true
	docker network rm nat_wan_net nat_lan_a nat_lan_b 2>/dev/null || true

## 进入 shell1 (peer-a)
shell1:
	$(COMPOSE) exec $(SHELL1_SVC) $(SHELL_BIN)

## 进入 shell2 (peer-b)
shell2:
	$(COMPOSE) exec $(SHELL2_SVC) $(SHELL_BIN)

## 进入 shell3 (stun-server)
shell3:
	$(COMPOSE) exec $(SHELL3_SVC) $(SHELL_BIN)

## 查看服务状态
ps:
	$(COMPOSE) ps

## 查看日志（可传 SVC=nat-a 过滤）
logs:
	$(COMPOSE) logs -f $(SVC)
