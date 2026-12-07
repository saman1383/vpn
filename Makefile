BIN      := samantun
BIN_PATH := /usr/local/bin/samantun
LDFLAGS  := -s -w

.PHONY: all build install uninstall clean tidy run vendor release-linux release version vet test

all: build

tidy:
	go mod tidy

# Sync the raw VERSION file (used by the updater's mirror path) with the
# app.Version constant, so they can never drift.
version:
	@grep -oE 'Version = "[^"]+"' internal/app/app.go | grep -oE 'v[0-9.]+' > VERSION
	@echo "VERSION -> $$(cat VERSION)"

# cgo is on: the Packet tunnel's pcap engine links against libpcap. The build
# needs a C compiler and the libpcap development headers (libpcap-dev /
# libpcap-devel); the installer puts them on the machine.
#
# Deliberately does NOT run `tidy` first. `go mod tidy` rewrites go.mod and
# go.sum, so building used to be able to add a module checksum as a side effect
# of compiling — the one file whose whole job is to say which modules are
# expected, edited by the step that consumes it. Run `make tidy` when the
# dependencies actually change, and commit the result.
build:
	CGO_ENABLED=1 go build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN) .

# Static analysis and the full suite — the same checks CI runs.
vet:
	go vet ./...

test:
	go test ./... -timeout 20m

vendor:
	go mod tidy
	go mod vendor

# Cross-compile Linux binaries. Because of cgo/libpcap these are dynamically
# linked against libpcap and each target arch needs its own C cross-toolchain
# and libpcap headers (e.g. gcc-aarch64-linux-gnu + libpcap-dev:arm64 for arm64).
release-linux:
	mkdir -p dist
	CGO_ENABLED=1 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/samantun-linux-amd64 .
	CGO_ENABLED=1 GOOS=linux GOARCH=arm64 CC=aarch64-linux-gnu-gcc go build -trimpath -ldflags "$(LDFLAGS)" -o dist/samantun-linux-arm64 .

# GitHub release assets: samantun_linux_<arch>.tar.gz, each containing a single
# `samantun` binary. These are what install.sh and the in-app updater download.
release: version release-linux
	mkdir -p release
	cp dist/samantun-linux-amd64 dist/samantun && tar -czf release/samantun_linux_amd64.tar.gz -C dist samantun && rm dist/samantun
	cp dist/samantun-linux-arm64 dist/samantun && tar -czf release/samantun_linux_arm64.tar.gz -C dist samantun && rm dist/samantun
	@# A checksum file published beside the assets is what lets the installer and
	@# the updater prove that a mirror handed them the real binary. Users on
	@# restricted networks fetch these through third-party proxies, so this is
	@# the only integrity check they get.
	cd release && (sha256sum samantun_linux_*.tar.gz > SHA256SUMS 2>/dev/null || shasum -a 256 samantun_linux_*.tar.gz > SHA256SUMS)
	@echo "Release assets ready in ./release"
	@cat release/SHA256SUMS

install: build
	install -m 0755 $(BIN) $(BIN_PATH)
	mkdir -p /etc/samantun
	@echo "Installed. Run: samantun"

uninstall:
	rm -f $(BIN_PATH)

run: build
	sudo ./$(BIN)

clean:
	rm -f $(BIN)
