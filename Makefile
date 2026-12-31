VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LICENSES := MIT,BSD-2-Clause,BSD-3-Clause,ISC,Apache-2.0
GO_LICENSES := go run github.com/google/go-licenses/v2@v2.0.1
NFPM := go run github.com/goreleaser/nfpm/v2/cmd/nfpm@v2.49.2

# A Debian version starts with a number, and "~" sorts before nothing: v0.2.0-rc1
# is 0.2.0~rc1, and 3 commits after it is 0.2.0~rc1+3.abc1234. Without a tag it is
# the time and the commit.
TAG_VERSION = $(shell echo '$(VERSION)' | sed -n -e 's/^v//' -e 's/-dirty$$/+dirty/' \
	-e 's/-\([0-9][0-9]*\)-g/+\1./' -e 's/-/~/g' -e '/^[0-9][0-9]*\./p')
DATE_VERSION = 0.0.0~$(shell TZ=UTC git log -1 --format=%cd --date=format-local:%Y%m%d%H%M%S).$(subst -,.,$(VERSION))
DEB_VERSION ?= $(or $(TAG_VERSION),$(DATE_VERSION))
ARCH ?= $(shell go env GOARCH)
OUT = build/$(ARCH)

.PHONY: check format vet web test screens scripts deb licenses mockup

# Everything that must pass before a change goes in.
check: format vet scripts test licenses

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

scripts:
	shellcheck packaging/postinst packaging/prerm packaging/postrm

# The Debian package, in build/. ARCH is amd64 or arm64.
deb: web
	mkdir -p $(OUT)
	CGO_ENABLED=0 GOOS=linux GOARCH=$(ARCH) go build -trimpath -ldflags "-s -w -X main.version=$(DEB_VERSION)" -o $(OUT)/knurlos ./cmd/knurlos
	$(GO_LICENSES) report ./cmd/knurlos --ignore github.com/tarikbc/KnurlOS --template packaging/libraries.tpl 2>/dev/null >$(OUT)/libraries.txt
	for part in "The Go language|$$(go env GOROOT)/LICENSE" "Barlow, the typeface|web/src/fonts/OFL.txt"; do \
		printf '\n%s\n\n' "==== $${part%%|*} ===="; cat "$${part#*|}"; done >>$(OUT)/libraries.txt
	ARCH=$(ARCH) DEB_VERSION=$(DEB_VERSION) OUT=$(OUT) SOURCE_DATE_EPOCH=$$(git log -1 --format=%ct) \
		$(NFPM) package --config packaging/nfpm.yaml --packager deb --target build/

# Our own module is left out: the tool does not know its license.
licenses:
	$(GO_LICENSES) check ./cmd/knurlos --ignore github.com/tarikbc/KnurlOS --allowed_licenses=$(LICENSES)

mockup:
	python3 mockup/build.py
