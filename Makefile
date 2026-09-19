GO ?= go
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

.PHONY: build test test-race lint fixtures mock clean

build:
	$(GO) build -ldflags "-X main.version=$(VERSION)" -o bin/rteval ./cmd/rteval
	$(GO) build -o bin/rteval-testtarget ./cmd/rteval-testtarget

test:
	$(GO) test ./...

test-race:
	$(GO) test -race -count=1 ./...

lint:
	$(GO) vet ./...

fixtures:
	$(MAKE) -C fixtures

# Run the mock live agent in the foreground.
mock: build
	./bin/rteval-testtarget -addr 127.0.0.1:9000

clean:
	rm -rf bin runs
