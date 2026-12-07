.PHONY: build test vet report install clean version help

BINARY   := bin/agentguard
VERSION  ?= 0.2.0-phase1
COMMIT   ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo dev)
LDFLAGS  := -s -w -X main.version=$(VERSION) -X main.commit=$(COMMIT)

# Keep builds working when the checkout has no usable VCS metadata.
BUILDVCS := -buildvcs=false

build:
	CGO_ENABLED=0 go build $(BUILDVCS) -ldflags="$(LDFLAGS)" -o $(BINARY) ./cmd/agentguard

test:
	CGO_ENABLED=0 go test $(BUILDVCS) -count=1 ./...
	CGO_ENABLED=1 go test $(BUILDVCS) -race -count=1 ./...

vet:
	CGO_ENABLED=0 go vet $(BUILDVCS) ./...

report: build
	./$(BINARY) report --file testdata/sample_validation.jsonl

install: build
	install -m 755 $(BINARY) /usr/local/bin/agentguard

clean:
	rm -rf bin/

version: build
	./$(BINARY) version

help:
	@echo "Targets: build test vet report install clean version"
