GO ?= go
OUT ?= /tmp/prism-out

.PHONY: build test fmt vet tidy check worker-local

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

worker-local:
	@test -n "$(IN)" || { echo "usage: make worker-local IN=clip.mp4 [OUT=/tmp/prism-out]"; exit 1; }
	$(GO) run ./services/worker/cmd/worker -local "$(IN)" -out "$(OUT)"
