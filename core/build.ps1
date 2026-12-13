# Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
# SPDX-License-Identifier: MIT
# Build DogeGo CLI for Windows (run from DogeGo repo root).
# Output: .\dogego.exe (ignored by repo *.exe rule)
#
# Falcon/Dilithium PQ work in this pure-Go build. Raccoon-G-44 needs
# CGO_ENABLED=1 -tags raccoon_g plus libgmp/libmpfr (MSYS2/MinGW) â€” see
# pqcrypto/raccoon_g/BUILD.md.
#
# Default build is windowless (GUI subsystem): double-click, Start Menu and sign-in
# autostart open no console window. From a terminal, dogego still prints there.
# -Console builds the classic console-subsystem exe (own console window, as before).
# Installers: .\packaging\package.ps1 (see docs/PACKAGING.md).
param([switch]$Console)
$ErrorActionPreference = "Stop"
Set-Location $PSScriptRoot
# Pebble (wallet.db + analytics) is pure Go when CGO is off; with CGO_ENABLED=1 the
# optional zstd dependency needs a C toolchain and go build fails on many Windows setups.
$env:CGO_ENABLED = "0"
$ldflags = "-H=windowsgui"
if ($Console) { $ldflags = "" }
go build -trimpath -buildvcs=true -ldflags "$ldflags" -o dogego.exe ./cmd/dogego
if ($LASTEXITCODE -ne 0) {
	Write-Error "go build failed (exit $LASTEXITCODE)"
	exit $LASTEXITCODE
}
Write-Host "OK: $PSScriptRoot\dogego.exe"
# Piping makes PowerShell wait for the GUI-subsystem exe and capture its output.
& .\dogego.exe version | Out-Host
