.PHONY: fmt tidy verify list build test run docker docker-arm clean

GO ?= go

## fmt: format all Go sources
fmt:
	$(GO) fmt ./...

## tidy: normalise go.mod/go.sum
tidy:
	$(GO) mod tidy

## verify: verify module checksums
verify:
	$(GO) mod verify

## list: list modules in readonly mode
list:
	$(GO) list -mod=readonly -m all

## build: compile every package
build:
	$(GO) build ./...

## test: run the full test suite
test:
	$(GO) test -timeout=120s -count=1 ./...

## run: start the platform locally on :47409
run:
	$(GO) run ./cmd/server

## docker: build the container image for the host architecture
docker:
	docker build -t patrol:latest .

## docker-arm: cross-build an arm64 image
docker-arm:
	docker buildx build --platform linux/arm64 -t patrol:arm64 --load .

## gate: run the full engineering gate sequence
gate: fmt tidy verify list build test

clean:
	$(GO) clean -testcache
