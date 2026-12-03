BIN ?= $(HOME)/.local/bin

.PHONY: build test install

build:
	go build -o pr-radar .

test:
	go test ./...

install:
	go build -o $(BIN)/pr-radar .
