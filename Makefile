VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LICENSES := MIT,BSD-2-Clause,BSD-3-Clause,ISC,Apache-2.0
GO_LICENSES := go run github.com/google/go-licenses/v2@v2.0.1

.PHONY: check format vet web test screens licenses mockup

# Everything that must pass before a change goes in.
check: format vet test licenses

format:
	@bad=$$(gofmt -l cmd internal words web tools test 2>/dev/null); \
	if [ -n "$$bad" ]; then echo "run gofmt -w on:"; echo "$$bad"; exit 1; fi

vet:
	go vet ./...
	go -C test vet ./...

# Puts the screens in web/dist. The program takes them from there when it is built.
web:
	go run ./tools/webbuild

test: web
	go test -race ./...

# The screens in a real Chrome. PICTURES=/a/folder keeps a picture of each one.
screens: web
	go -C test test -race -count=1 ./screens

# Our own module is left out: the tool does not know its license.
licenses:
	$(GO_LICENSES) check ./cmd/knurlos --ignore github.com/tarikbc/KnurlOS --allowed_licenses=$(LICENSES)

mockup:
	python3 mockup/build.py
