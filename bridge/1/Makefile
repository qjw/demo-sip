NAT_DIR := $(patsubst %/,%,$(dir $(lastword $(MAKEFILE_LIST))))
COMPOSE_FILE := $(NAT_DIR)/docker-commpose.yml

ICE_IMAGE ?= ccr.ccs.tencentyun.com/kingqiu/ice-nat:trixie
COMPOSE := ICE_IMAGE=$(ICE_IMAGE) docker compose -f $(COMPOSE_FILE)

SHELL_SVC ?= server
SHELL_BIN ?= bash

.PHONY: up down shell ps logs test

## 启动
up:
	$(COMPOSE) up -d --remove-orphans

## 停止并清理所有容器、网络与卷
down:
	$(COMPOSE) down -v --remove-orphans || true

## 进入 shell
shell:
	$(COMPOSE) exec $(SHELL_SVC) $(SHELL_BIN)

## 查看服务状态
ps:
	$(COMPOSE) ps

## 查看日志（可传 SVC=nat-a 过滤）
logs:
	$(COMPOSE) logs -f $(SVC)

## 临时启动一个测试容器
test:
	docker run --rm -it "$(ICE_IMAGE)" $(SHELL_BIN)