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
GOROOT = $(shell go env GOROOT)
OUT = build/$(ARCH)
DEBS = build

.PHONY: check format vet web test screens scripts deb vm weight licenses mockup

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
	go -C test test -race -count=1 ./address

# The screens in a real Chrome. PICTURES=/a/folder keeps a picture of each one.
screens: web
	go -C test test -race -count=1 ./screens

scripts:
	shellcheck packaging/postinst packaging/prerm packaging/postrm

# The Debian package, in build/. ARCH is amd64 or arm64.
deb: web
	mkdir -p $(OUT) $(DEBS)
	rm -f $(DEBS)/knurlos_*_$(ARCH).deb
	CGO_ENABLED=0 GOOS=linux GOARCH=$(ARCH) go build -trimpath -ldflags "-s -w -X main.version=$(DEB_VERSION)" -o $(OUT)/knurlos ./cmd/knurlos
	$(GO_LICENSES) report ./cmd/knurlos --ignore github.com/tarikbc/KnurlOS --template packaging/libraries.tpl 2>/dev/null >$(OUT)/libraries.txt
	printf '\n==== The Go language ====\n\n' >>$(OUT)/libraries.txt
	cat "$(firstword $(wildcard $(GOROOT)/LICENSE $(GOROOT)/../LICENSE))" >>$(OUT)/libraries.txt
	printf '\n==== Barlow, the typeface ====\n\n' >>$(OUT)/libraries.txt
	cat web/src/fonts/OFL.txt >>$(OUT)/libraries.txt
	ARCH=$(ARCH) DEB_VERSION=$(DEB_VERSION) OUT=$(OUT) SOURCE_DATE_EPOCH=$$(git log -1 --format=%ct) \
		$(NFPM) package --config packaging/nfpm.yaml --packager deb --target $(DEBS)/

# Each selector is a separate Go invocation with its own deadline. Local runs
# build the packages once. The CI matrix comes from this same list.
VM_CORE := TestInstall|TestLook|TestUnlock|TestAlert
STORAGE_GROUPS := inspect preview keep consent keys layout-small layout-large change recover care \
	setup-before setup-after pass-before pass-after paper-before paper-after job-before job-after loss
inspect      := ^TestStorage(Unknown|BootDisk|HostileFiles|Stale)$$
preview      := ^TestStoragePreview$$
keep         := ^TestStorageKeep$$
consent      := ^TestStorage(Consent|Retry|Full|Hang)$$
keys         := ^TestStorage(Keys|KeyMemory|KeyPrivacy)$$
layout-small := ^TestStorageLayout$$/^[123]_disks
layout-large := ^TestStorageLayout$$/^4_disks
change       := ^TestStorage(Add|Replace|Capacity)$$
recover      := ^TestStorage(Migration|Restore|Remove)$$
care         := ^TestStorage(Care|Damage)$$
setup-before := ^TestStorageSetupCut$$/^before_
setup-after  := ^TestStorageSetupCut$$/^after_
pass-before  := ^TestStorageKeyCut$$/^passphrase$$/^before_
pass-after   := ^TestStorageKeyCut$$/^passphrase$$/^after_
paper-before := ^TestStorageKeyCut$$/^recovery$$/^before_
paper-after  := ^TestStorageKeyCut$$/^recovery$$/^after_
job-before   := ^TestStorageJobCut$$/./^before_
job-after    := ^TestStorageJobCut$$/./^after_
loss         := ^TestStorageLoss$$

.PHONY: vm-packages vm-core storage storage-matrix $(addprefix storage-,$(STORAGE_GROUPS))
vm-packages:
	$(MAKE) deb DEBS=build/old DEB_VERSION=0.0.1~1
	$(MAKE) deb DEBS=build/new DEB_VERSION=0.0.1~2

define run-vm
ARCH=$(ARCH) DEB=$$(ls "$(CURDIR)"/build/old/*_$(ARCH).deb) DEB_NEWER=$$(ls "$(CURDIR)"/build/new/*_$(ARCH).deb) \
	go -C test test -v -count=1 -timeout 20m ./vm -run '$(1)'
endef

# make vm runs the core and every storage group. RUN selects one Go pattern.
vm: vm-packages
	$(call run-vm,$(or $(RUN),$(VM_CORE)))
ifeq ($(strip $(RUN)),)
	$(foreach g,$(STORAGE_GROUPS),$(call run-vm,$($(g))) &&) :
endif

vm-core: vm-packages
	$(call run-vm,$(VM_CORE))

# Use make storage-preview for a single group, or make storage for all groups.
storage: vm-packages
	$(foreach g,$(STORAGE_GROUPS),$(call run-vm,$($(g))) &&) :

$(addprefix storage-,$(STORAGE_GROUPS)): vm-packages
	$(call run-vm,$($(patsubst storage-%,%,$@)))

storage-matrix:
	@printf '["vm","weight"'
	@printf ',"storage-%s"' $(STORAGE_GROUPS)
	@printf ']\n'

# What the panel uses when nobody uses it, and when a page is open. This takes 13
# minutes.
weight:
	$(MAKE) vm RUN=TestWeight

# Our own module is left out: the tool does not know its license.
licenses:
	$(GO_LICENSES) check ./cmd/knurlos --ignore github.com/tarikbc/KnurlOS --allowed_licenses=$(LICENSES)

mockup:
	python3 mockup/build.py
