VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LICENSES := MIT,BSD-2-Clause,BSD-3-Clause,ISC,Apache-2.0
GO_LICENSES := go run github.com/google/go-licenses/v2@v2.0.1

.PHONY: check format vet test licenses mockup

# Everything that must pass before a change goes in.
check: format vet test licenses

format:
	@bad=$$(gofmt -l cmd internal words web tools test 2>/dev/null); \
	if [ -n "$$bad" ]; then echo "run gofmt -w on:"; echo "$$bad"; exit 1; fi

vet:
	go vet ./...

test:
	go test -race ./...

# Our own module is left out: the tool does not know its license.
licenses:
	$(GO_LICENSES) check ./cmd/knurlos --ignore github.com/tarikbc/KnurlOS --allowed_licenses=$(LICENSES)

mockup:
	python3 mockup/build.py
