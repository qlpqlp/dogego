# Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
# SPDX-License-Identifier: MIT
#
# Build the DogeGo Windows installer (Inno Setup) into dist\windows\.
#
#   .\packaging\package.ps1                      pure-Go GUI build + installer + manifest
#   .\packaging\package.ps1 -Exe dist\dogego-windows-amd64.exe   package a prebuilt (CGO) exe
#   .\packaging\package.ps1 -Exe dist\dogego-windows-arm64.exe -Arch arm64
#   .\packaging\package.ps1 -SkipInstaller       only binary, artwork and manifest (no Inno Setup)
#
# Inno Setup 6.3+ (free): winget install JRSoftware.InnoSetup, or choco install innosetup.
param(
	[string]$Exe = "",
	[string]$Arch = "",
	[string]$Dist = "dist",
	[string]$Iscc = "",
	[switch]$SkipInstaller,
	[switch]$SkipManifest
)
$ErrorActionPreference = "Stop"
Set-Location (Split-Path -Parent $PSScriptRoot)

function Invoke-Checked([string]$what, [scriptblock]$cmd) {
	& $cmd
	if ($LASTEXITCODE -ne 0) { throw "$what failed (exit $LASTEXITCODE)" }
}

function Resolve-WindowsArch([string]$exePath, [string]$archHint) {
	$hint = ($archHint).Trim().ToLowerInvariant()
	if ($hint -eq "x64") { $hint = "amd64" }
	if ($hint -eq "aarch64") { $hint = "arm64" }
	if ($hint -in @("amd64", "arm64")) { return $hint }
	$name = [IO.Path]::GetFileName(($exePath).ToLowerInvariant())
	if ($name -match "arm64|aarch64") { return "arm64" }
	return "amd64"
}

$work = Join-Path $Dist "work"
$out = Join-Path $Dist "windows"
$art = Join-Path $work "art"
New-Item -ItemType Directory -Force -Path $work, $out | Out-Null

$version = (& go run ./packaging/tools/pkgtool version).Trim()
$numver = (& go run ./packaging/tools/pkgtool version -numeric).Trim()
if (-not $version) { throw "could not read version" }
Write-Host "==> DogeGo $version"

if (-not $Exe) {
	$Arch = Resolve-WindowsArch "" $Arch
	$Exe = Join-Path $work ("dogego-windows-" + $Arch + ".exe")
	Write-Host "==> go build $Exe (windowless GUI subsystem, CGO_ENABLED=0, GOARCH=$Arch)"
	$env:CGO_ENABLED = "0"
	$env:GOOS = "windows"
	$env:GOARCH = $Arch
	Invoke-Checked "go build" { go build -trimpath -buildvcs=true -ldflags "-s -w -H=windowsgui" -o $Exe ./cmd/dogego }
	Remove-Item Env:GOOS, Env:GOARCH
}
if (-not (Test-Path $Exe)) { throw "missing $Exe" }
$Arch = Resolve-WindowsArch $Exe $Arch
$rawName = "dogego-windows-$Arch.exe"
Copy-Item -Force $Exe (Join-Path $out $rawName)

$setupArch = if ($Arch -eq "arm64") { "arm64" } else { "x64" }
$archAllowed = if ($Arch -eq "arm64") { "arm64" } else { "x64compatible" }

Write-Host "==> artwork"
Invoke-Checked "pkgtool images" { go run ./packaging/tools/pkgtool images -out $art }

if (-not $SkipInstaller) {
	if (-not $Iscc) {
		$candidates = @(
			(Get-Command ISCC.exe -ErrorAction SilentlyContinue | Select-Object -ExpandProperty Source),
			"${env:ProgramFiles(x86)}\Inno Setup 6\ISCC.exe",
			"$env:ProgramFiles\Inno Setup 6\ISCC.exe",
			"$env:LOCALAPPDATA\Programs\Inno Setup 6\ISCC.exe"
		) | Where-Object { $_ -and (Test-Path $_) }
		$Iscc = $candidates | Select-Object -First 1
	}
	if (-not $Iscc) {
		throw "Inno Setup compiler (ISCC.exe) not found. Install it with: winget install JRSoftware.InnoSetup (or pass -Iscc PATH, or -SkipInstaller)"
	}
	$exeAbs = (Resolve-Path $Exe).Path
	$artAbs = (Resolve-Path $art).Path
	$outAbs = (Resolve-Path $out).Path
	$rootAbs = (Get-Location).Path
	Write-Host "==> Inno Setup ($Iscc) arch=$setupArch"
	Invoke-Checked "ISCC" {
		& $Iscc /Q "/DAppVersion=$version" "/DAppVersionNumeric=$numver" "/DSourceExe=$exeAbs" `
			"/DArtDir=$artAbs" "/DOutputDir=$outAbs" "/DSourceRoot=$rootAbs" `
			"/DAppArch=$setupArch" "/DArchitecturesAllowedValue=$archAllowed" `
			packaging\windows\dogego.iss
	}
	Write-Host "OK: $out\DogeGo-$version-Setup-$setupArch.exe"
}

if (-not $SkipManifest) {
	Invoke-Checked "pkgtool manifest" { go run ./packaging/tools/pkgtool manifest -dist $Dist }
}
