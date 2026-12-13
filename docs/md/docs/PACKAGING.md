# Installers and packaging

DogeGo ships as a raw binary per platform plus native installers built with free,
open-source tools. Everything is produced by `.github/workflows/release.yml` on native
runners when a `v*` tag is pushed, and can be built locally with the scripts in
`core/packaging/`.

## Release files

| Platform | File | Tool |
|----------|------|------|
| Windows x64 | `DogeGo-<version>-Setup-x64.exe`, `dogego-windows-amd64.exe` | [Inno Setup](https://jrsoftware.org/isinfo.php) 6.3+ + raw exe |
| Windows arm64 | `DogeGo-<version>-Setup-arm64.exe`, `dogego-windows-arm64.exe` | same (native `windows-11-arm` runner) |
| macOS Apple Silicon | `DogeGo-<version>-mac-arm64.dmg` | `hdiutil`, `iconutil`, `codesign` (built into macOS) |
| macOS Intel | `DogeGo-<version>-mac-amd64.dmg` | same |
| Linux (Debian, Ubuntu) | `dogego_<version>_amd64.deb`, `_arm64.deb` | [nFPM](https://nfpm.goreleaser.com) |
| Linux (Fedora, RHEL, openSUSE) | `dogego-<version>.x86_64.rpm`, `.aarch64.rpm` | nFPM |
| Linux (portable) | `DogeGo-<version>-x86_64.AppImage`, `-aarch64.AppImage` | [appimagetool](https://github.com/AppImage/appimagetool) |
| All | `dogego-<os>-<arch>[.exe]` | raw binary, used by the in-app updater |
| All | `checksums.txt`, `manifest.json`, `<file>.sha256` | `packaging/tools/pkgtool` |

Canonical release host: [dogego-org/dogego](https://github.com/dogego-org/dogego/releases).

`manifest.json` lists every file with `version`, `platform`, `arch`, `kind`, `size` and
`sha256`. Verify a download with `sha256sum -c checksums.txt --ignore-missing` (Linux),
`shasum -a 256 -c checksums.txt --ignore-missing` (macOS) or `Get-FileHash` (Windows).

Package names deliberately avoid the `<os>-<arch>` pattern of the raw binaries
(`mac-arm64`, `Setup-x64`, Debian/RPM arch names). Older DogeGo builds pick the first
release asset that contains both an OS and an arch name, so this keeps their in-app
updater on the raw binary. Current builds also skip installers and packages explicitly.

## Installing

**Windows.** Run the Setup. The first screen asks for the installer language (English,
French, Portuguese (Portugal), German, Chinese, Japanese). English is the default; the
chosen language is used for the rest of Setup and is written to
`%AppData%\DogeGo\installer-locale` so the dashboard and first-run wizard open in that
language until you change it in the language menu. Setup installs to
`C:\Program Files\DogeGo`, adds Start Menu shortcuts (DogeGo, Uninstall DogeGo), an
optional desktop shortcut, and registers in Settings > Apps with version and publisher.
The **Start DogeGo automatically when I sign in** task (checked by default) registers the
same per-user entry the setup wizard would (Task Scheduler, or the current-user Run key
when Task Scheduler is not allowed), so the node starts again after a reboot. When chosen
in Setup, the first-run wizard does not ask again; change it later in **Settings**.
Upgrading keeps your choice and replaces only the program files. Uninstall removes the
program, the shortcuts and the sign-in entry; your data directory (chain data, wallet) is
never deleted.

**macOS.** Open the `.dmg` and drag **DogeGo** to **Applications**. DogeGo runs as a
menu bar app (no Dock icon) and opens the dashboard in your browser. The setup wizard
asks whether to start at sign-in (a LaunchAgent in `~/Library/LaunchAgents`), because a
drag-and-drop install has no installer step to ask. To uninstall, quit DogeGo from the
menu bar, run `/Applications/DogeGo.app/Contents/MacOS/dogego autostart disable`, then move
the app to the Trash.

**Linux.** `sudo apt install ./dogego_<version>_amd64.deb` or
`sudo dnf install ./dogego-<version>.x86_64.rpm`. This installs `/usr/bin/dogego`, a
desktop menu entry and icons. Start it from the menu or run `dogego`. Package managers
cannot ask questions, so the setup wizard offers start at sign-in (systemd user unit,
or XDG autostart). Remove with `sudo apt remove dogego` or `sudo dnf remove dogego`; run
`dogego autostart disable` first to remove the per-user sign-in entry.

**AppImage.** `chmod +x DogeGo-*.AppImage` and run it. Sign-in autostart points at the
`.AppImage` file itself, so keep it in a stable place (for example `~/Applications`).

### Reusing an existing data folder

After a reinstall or on a new machine, point the setup wizard's **Data directory** at
your old DogeGo folder (the one that contains `mainnet/` or `testnet/`). The wizard
reports what it found (headers, blocks, chainstate, wallet) and switches the network to
match when only one network has data. Nothing in the folder is deleted, and the node
continues syncing from where it stopped. An encrypted `wallet.json` is kept as is; the
last step asks for its passphrase and checks it before saving. Dogecoin Core's own
`blocks/` and `chainstate/` cannot be read by DogeGo and are left untouched.

## Start at sign-in from the command line

```text
dogego autostart enable      set autostart in dogecoinconf.json and register the OS entry
dogego autostart disable     remove the OS entry and set autostart to disable
dogego autostart status      show platform, method, config value and any installer choice
```

Before the setup wizard has created `dogecoinconf.json`, `enable` and `disable` record the
choice; the wizard then applies it and hides its own question. `-conf PATH` selects a
config file; `-if-unconfigured` (used by the Windows Setup) only records the choice when
no config exists yet.

## Windows: no console window

Release and installer builds use the Windows GUI subsystem (`-ldflags -H=windowsgui`), so
double-click, Start Menu and sign-in autostart open no console window. Sign-in entries
launch `dogego.exe node -conf <path> ...` directly (older builds wrapped it in `cmd.exe`,
which flashed a console; those entries are rewritten automatically on the next start).

- From a terminal, `dogego` attaches to that terminal, so `dogego version`, `dogego cert ...`
  and the node log still print there.
- Without a terminal, stdout and stderr go to `%LOCALAPPDATA%\DogeGo\logs\dogego-stdio.log`
  (rotated at 16 MB). `debug.log` in the data directory is unchanged.
- Logoff, restart and shutdown still save chain data: a hidden window handles
  `WM_QUERYENDSESSION` / `WM_ENDSESSION` and shows "DogeGo is saving Dogecoin chain data"
  while the flush runs.
- `.\build.ps1` builds the windowless exe; `.\build.ps1 -Console` builds the classic
  console exe.

## In-app updates

User-facing steps (banner → download → install): **[UPGRADES.md](UPGRADES.md)**.

| Install | How the tray / dashboard update works |
|---------|----------------------------------------|
| Raw binary in a writable folder | Downloads `dogego-<os>-<arch>`, verifies SHA256, swaps the binary and restarts (unchanged) |
| Windows Setup (Program Files) | Downloads the new `Setup-x64.exe`, verifies SHA256, runs it silently. Setup waits for the node to finish its shutdown flush (`DogeGoNodeRunning` mutex), upgrades and starts DogeGo again |
| `.deb`, `.rpm`, AppImage, other read-only folders | Refuses the in-place swap with a clear message; install the new package instead |

## Publishing a release (GitHub)

`.github/workflows/release.yml` builds every platform when you push a version tag:

1. Set `ClientVersion` (and `Beta`) in `version/version.go`. For this tree that is
   **`0.1.1`** with `Beta = true`, so the package version is **`0.1.1-beta`**.
2. Commit, then tag and push the same string: `git tag v0.1.1-beta` and
   `git push origin v0.1.1-beta`. The tag without the leading `v` must match
   `go run ./packaging/tools/pkgtool version` or the publish job fails.
3. The workflow builds native CGO binaries on Windows, macOS (Intel + Apple Silicon) and
   Linux (amd64 + arm64), then packages:
   - Windows: Inno Setup `DogeGo-<version>-Setup-x64.exe` (language dialog above)
   - macOS: `.dmg` per arch
   - Linux: `.deb`, `.rpm`, `.AppImage`
4. It publishes a GitHub Release with `checksums.txt` and `manifest.json`.
5. A follow-up job rewrites `docs/data/latest-release.json` (and the embedded fallback in
   `docs/index.html`), syncs the guide markdown, and deploys GitHub Pages so dogego.org
   download buttons and the in-app updater see the new assets. The site also reads the
   GitHub Releases API directly; the JSON file is the rate-limit / offline fallback.

`workflow_dispatch` on that workflow builds the same artifacts without publishing unless
you push a `v*` tag.

## Building locally

All commands run from the `core/` directory. Local builds are pure Go
(`CGO_ENABLED=0`, Falcon/Dilithium PQ); official releases add Raccoon-G with CGO on
native runners (see [RACCOON_G_BUILD.md](RACCOON_G_BUILD.md)).

**Windows** (PowerShell, Inno Setup 6.3+ via `winget install JRSoftware.InnoSetup`):

```powershell
.\packaging\package.ps1                  # GUI exe + Setup + checksums + manifest in dist\
.\packaging\package.ps1 -SkipInstaller   # without Inno Setup (binary, artwork, manifest)
.\packaging\package.ps1 -Exe path\to\dogego.exe   # package a prebuilt exe
```

**macOS / Linux** (`nfpm` for deb/rpm, optional `appimagetool` for AppImage):

```sh
make build      # dist/work/dogego-<os>-<arch>
make package    # installers for this OS into dist/<platform>/
make release    # clean, package, then dist/checksums.txt and dist/manifest.json
GOARCH=arm64 make package   # other arch (macOS can build both on one Mac)
```

`make` on Windows (Git Bash or MSYS2) calls `packaging/package.ps1`. Output layout:

```text
dist/
  windows/DogeGo-<version>-Setup-x64.exe, dogego-windows-amd64.exe
  macos/DogeGo-<version>-mac-arm64.dmg, DogeGo-<version>-mac-amd64.dmg, dogego-darwin-<arch>
  linux/dogego_<version>_amd64.deb, dogego-<version>.x86_64.rpm, DogeGo-<version>-x86_64.AppImage
  checksums.txt
  manifest.json
  work/      (intermediate files: artwork, staged .app, AppDir)
```

The version comes from `version/version.go` (`go run ./packaging/tools/pkgtool version`).
Installer artwork (Inno Setup wizard images with the DogeGo logo, name and version,
icons, `dogego.ico`, macOS `.icns`) is rendered from `ui/static/dogego_idle.png` by
`pkgtool images` on every build, so it always shows the current version.

GoReleaser is not used: the release binaries need CGO on native runners and the
Windows/macOS installers need native tools, so the workflow calls nFPM, Inno Setup and
`hdiutil` directly. This keeps every tool free and open source with no paid tier.

## Code signing and notarization (optional)

Unsigned builds work but show OS warnings.

- **Windows:** SmartScreen may say "Windows protected your PC" (More info > Run anyway).
  To sign, add a `SignTool=` line to `packaging/windows/dogego.iss` (Inno Setup `[Setup]`)
  that calls `signtool sign /fd sha256 /tr <timestamp-url> /td sha256 $f` with your
  Authenticode certificate, and sign `dogego.exe` before packaging.
- **macOS:** builds are ad-hoc signed, so Gatekeeper asks on first launch (right-click
  the app > Open, or System Settings > Privacy & Security > Open Anyway). With an Apple
  Developer ID, set `MACOS_SIGN_IDENTITY="Developer ID Application: ..."` (hardened
  runtime signing) and `MACOS_NOTARY_PROFILE=<profile>` (created with
  `xcrun notarytool store-credentials`); `package.sh` then signs, notarizes and staples the
  `.dmg`. In CI, import the certificate into a temporary keychain before the package step.
- **Linux:** packages are unsigned. Publish `checksums.txt`; sign it with GPG if you host
  an apt or rpm repository.

## Limitations

- **Linux glibc.** Release binaries link glibc dynamically (GMP/MPFR/zstd are static), so
  the `.deb`, `.rpm` and AppImage need a glibc at least as new as the build runner
  (`ubuntu-latest`). Very old distributions should build from source.
- **AppImage.** Needs FUSE 2 (`libfuse2`, `libfuse2t64` on Ubuntu 24.04) to mount; without
  it run `./DogeGo-*.AppImage --appimage-extract-and-run`. Moving the file breaks a
  registered sign-in entry (run `autostart enable` again). No in-app self-update.
- **macOS.** Separate Intel and Apple Silicon disk images (no universal binary) because
  each is a native CGO build. Not notarized unless you configure signing.
- **Startup option at install time** exists only in the Windows Setup. DMG and Linux
  packages have no interactive install step, so the first-run wizard asks instead.
- **Package removal** on Linux cannot reach per-user files (`~/.config/systemd/user`,
  `~/.config/autostart`); use `dogego autostart disable` first.
