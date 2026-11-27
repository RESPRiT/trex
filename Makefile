# trex builds against libghostty-vt, built from the ghostty commit that the
# pinned go.mitchellh.com/libghostty expects. Rex's own server pins the same
# binding version, so trex decodes the server's terminal snapshots.
#
#   make deps          build libghostty-vt for this machine and linux-amd64
#   make               build ./trex for this machine
#   make linux-amd64   cross-compile dist/trex-linux-amd64 (needs zig)

GHOSTTY_COMMIT := 74d1983f27eb004ef442c8353bd703eba19c93b6
ZIG_VERSION    := 0.17.1

DEPS    ?= $(CURDIR)/.deps
ZIG     ?= zig
GHOSTTY := $(DEPS)/ghostty
OUT     := $(DEPS)/out

NATIVE_ZIG_TARGET := $(shell uname -m | sed -e 's/arm64/aarch64/')-$(shell uname -s | tr A-Z a-z | sed -e 's/darwin/macos/' -e 's/linux/linux-gnu/')
NATIVE := $(OUT)/native

export PKG_CONFIG := $(CURDIR)/scripts/pkg-config

.PHONY: all build deps test linux-amd64 linux-arm64 clean

all: build

build: $(NATIVE)/.built
	PKG_CONFIG_PATH=$(NATIVE)/lib/pkgconfig go build -o trex ./cmd/trex

test: $(NATIVE)/.built
	PKG_CONFIG_PATH=$(NATIVE)/lib/pkgconfig go test ./...

deps: $(NATIVE)/.built $(OUT)/linux-amd64/.built

$(GHOSTTY)/.fetched:
	mkdir -p $(GHOSTTY)
	cd $(GHOSTTY) && git init -q && (git remote add origin https://github.com/ghostty-org/ghostty.git || true) \
		&& git fetch -q --depth 1 origin $(GHOSTTY_COMMIT) && git checkout -q FETCH_HEAD
	touch $@

$(NATIVE)/.built: $(GHOSTTY)/.fetched
	cd $(GHOSTTY) && $(ZIG) build -Demit-lib-vt -Demit-xcframework=false -Doptimize=ReleaseFast \
		-Dtarget=$(NATIVE_ZIG_TARGET) --prefix $(NATIVE)
	touch $@

$(OUT)/%/.built: $(GHOSTTY)/.fetched
	cd $(GHOSTTY) && $(ZIG) build -Demit-lib-vt -Demit-xcframework=false -Doptimize=ReleaseFast \
		-Dtarget=$(ZIG_TARGET_$*) --prefix $(OUT)/$*
	touch $@

# On Linux the native target is one of the cross targets: alias it to native
# instead of building the same library twice.
NATIVE_ALIAS_x86_64-linux-gnu  := linux-amd64
NATIVE_ALIAS_aarch64-linux-gnu := linux-arm64
NATIVE_ALIAS := $(NATIVE_ALIAS_$(NATIVE_ZIG_TARGET))
ifneq ($(NATIVE_ALIAS),)
$(OUT)/$(NATIVE_ALIAS)/.built: $(NATIVE)/.built
	rm -rf $(OUT)/$(NATIVE_ALIAS)
	ln -s native $(OUT)/$(NATIVE_ALIAS)
endif

ZIG_TARGET_linux-amd64 := x86_64-linux-gnu
ZIG_TARGET_linux-arm64 := aarch64-linux-gnu
GOARCH_linux-amd64 := amd64
GOARCH_linux-arm64 := arm64

linux-amd64 linux-arm64: %: $(OUT)/%/.built
	mkdir -p dist
	CGO_ENABLED=1 GOOS=linux GOARCH=$(GOARCH_$*) \
	CC="$(ZIG) cc -target $(ZIG_TARGET_$*)" CXX="$(ZIG) c++ -target $(ZIG_TARGET_$*)" \
	PKG_CONFIG_PATH=$(OUT)/$*/lib/pkgconfig \
		go build -o dist/trex-$* ./cmd/trex

clean:
	rm -rf trex dist
