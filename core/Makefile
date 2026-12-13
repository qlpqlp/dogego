# Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
# SPDX-License-Identifier: MIT
#
# make build    compile dogego for this OS/arch into dist/work/
# make package  build installers for this OS into dist/<platform>/ (see docs/PACKAGING.md)
# make release  clean dist/, package, then write checksums.txt and manifest.json
# make clean    remove dist/
#
# Installers need the native OS: Inno Setup on Windows, hdiutil/iconutil on macOS,
# nfpm (and optionally appimagetool) on Linux. Official CGO (Raccoon-G) release
# builds run in .github/workflows/release.yml; local builds here are pure Go.

GOOS   ?= $(shell go env GOOS)
GOARCH ?= $(shell go env GOARCH)
DIST   ?= dist
PKGTOOL = go run ./packaging/tools/pkgtool

ifeq ($(GOOS),windows)
EXE     = dogego-windows-$(GOARCH).exe
LDFLAGS = -s -w -H=windowsgui
else
EXE     = dogego-$(GOOS)-$(GOARCH)
LDFLAGS = -s -w
endif

.PHONY: build package release clean version

version:
	@$(PKGTOOL) version

build:
	mkdir -p $(DIST)/work
	CGO_ENABLED=0 GOOS=$(GOOS) GOARCH=$(GOARCH) go build -trimpath -buildvcs=true -ldflags="$(LDFLAGS)" -o $(DIST)/work/$(EXE) ./cmd/dogego

ifeq ($(GOOS),windows)
package: build
	powershell -NoProfile -ExecutionPolicy Bypass -File packaging/package.ps1 -Exe $(DIST)/work/$(EXE) -Dist $(DIST) -SkipManifest
else
package: build
	BIN=$(DIST)/work/$(EXE) DIST=$(DIST) SKIP_MANIFEST=1 GOARCH=$(GOARCH) bash packaging/package.sh
endif

release: clean package
	$(PKGTOOL) manifest -dist $(DIST)

clean:
	rm -rf $(DIST)
