.DEFAULT_GOAL := build

WEB_DIR ?= web

.PHONY: up infra down build server worker web test

up:
	docker compose up -d --build

infra:
	docker compose up -d postgres redis minio

down:
	docker compose down

build:
	mkdir -p bin
	go build -o bin/knopilot-server ./cmd/server
	go build -o bin/knopilot-worker ./cmd/worker

# 两个入口都在启动时将 .env 中的变量加载到进程环境。
server:
	go run ./cmd/server

worker:
	go run ./cmd/worker

web:
	npm --prefix "$(WEB_DIR)" run dev

test:
	go test -race -count=1 ./...
	npm --prefix "$(WEB_DIR)" run build
