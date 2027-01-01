NAT_DIR := $(patsubst %/,%,$(dir $(lastword $(MAKEFILE_LIST))))
COMPOSE_FILE := $(NAT_DIR)/docker-commpose.yml

ICE_IMAGE ?= ccr.ccs.tencentyun.com/kingqiu/ice-nat:trixie
COMPOSE := ICE_IMAGE=$(ICE_IMAGE) docker compose -f $(COMPOSE_FILE)

SHELL_SVC1 ?= server1
SHELL_SVC2 ?= server2
SHELL_SVC3 ?= server3
SHELL_BIN ?= bash

.PHONY: up down shell1 shell2 shell3 ps logs test

## 启动
up:
	$(COMPOSE) up -d --remove-orphans

## 停止并清理所有容器、网络与卷
down:
	$(COMPOSE) down -v --remove-orphans || true
	docker network rm nat_wan_net 2>/dev/null || true

## 进入 shell
shell1:
	$(COMPOSE) exec $(SHELL_SVC1) $(SHELL_BIN)

## 进入 shell
shell2:
	$(COMPOSE) exec $(SHELL_SVC2) $(SHELL_BIN)

## 进入 shell
shell3:
	$(COMPOSE) exec $(SHELL_SVC3) $(SHELL_BIN)

## 查看服务状态
ps:
	$(COMPOSE) ps

## 查看日志（可传 SVC=nat-a 过滤）
logs:
	$(COMPOSE) logs -f $(SVC)