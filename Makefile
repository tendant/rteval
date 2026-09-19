GO ?= go

.PHONY: build test lint fixtures clean

build:
	$(GO) build ./...

test:
	$(GO) test ./...

lint:
	$(GO) vet ./...

fixtures:
	$(MAKE) -C fixtures

clean:
	rm -rf bin runs
