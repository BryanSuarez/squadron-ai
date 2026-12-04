# +src marca un build desde el código: sq update no lo pisa sin -force aunque
# coincida con una etiqueta publicada.
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)+src
LDFLAGS := -s -w -X github.com/BryanSuarez/squadron-ai/internal/cli.Version=$(VERSION)

.PHONY: build install test check

build:
	go build -ldflags "$(LDFLAGS)" -o bin/sq ./cmd/sq

install:
	go install -ldflags "$(LDFLAGS)" ./cmd/sq

test:
	go test ./...

check:
	@test -z "$$(gofmt -l .)" || (gofmt -l . && echo "corre gofmt -w ." && exit 1)
	go vet ./...
	go test -race ./...
