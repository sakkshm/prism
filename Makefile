GO ?= go

.PHONY: build test fmt vet tidy check

build:
	$(GO) build ./...

test:
	$(GO) test -race ./...

fmt:
	$(GO) fmt ./...

vet:
	$(GO) vet ./...

tidy:
	$(GO) mod tidy

check: fmt vet test
