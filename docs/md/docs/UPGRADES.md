# Upgrading DogeGo

DogeGo is open source (MIT). Updates come from **GitHub Releases**. There is **no license key** and no paid update period.

Release source: [dogego-org/dogego](https://github.com/dogego-org/dogego/releases) only.

Your **data directory** (headers, blocks, wallet) is never deleted by an upgrade. Only program files are replaced.

---

## What you will see

1. **Check** - About every 24 hours (or when you click **Check now**), DogeGo asks GitHub for the newest release that matches your OS/CPU.
2. **Notify** - If a newer version exists:
   - Overview banner at the top of the dashboard
   - Settings → Software updates
   - System tray menu (desktop builds)
   - One native OS notification per new version (Windows balloon, macOS Notification Center, Linux `notify-send`)
3. **You choose** - Nothing installs until you click **Download** and/or **Install update**. DogeGo does not auto-run a Setup in the background.
4. **Verify** - Downloaded files are checked against the release `.sha256` sidecar when GitHub publishes one.
5. **Apply** - Depends on how you installed DogeGo (below).

Disable checks: set environment variable `DOGEGO_NO_UPDATE_CHECK=1`.

---

## Windows (installed with Setup)

Typical path: `C:\Program Files\DogeGo` (folder also contains `unins000.exe`).

### In the app (recommended)

1. Open the dashboard (or use the tray icon).
2. When a banner says an update is available, read the version note.
3. Optional: **Release notes** opens the GitHub release page.
4. Optional: **Download Setup** saves `DogeGo-*-Setup-x64.exe` under your data dir `updates/` folder (SHA256 verified).
5. Click **Install update (Setup)**.
6. DogeGo downloads the Setup if needed, verifies it, then starts the installer silently (`/SILENT /UPDATE=1`).
7. The running node exits so Setup can replace Program Files (Setup waits on the `DogeGoNodeRunning` mutex while chain data flushes).
8. Setup finishes and starts DogeGo again.
9. Hard-refresh the browser (**Ctrl+Shift+R**) so the dashboard loads new UI files.

### Manual Setup (USB / offline)

1. Download `DogeGo-<version>-Setup-x64.exe` (and `.sha256` if present) from GitHub Releases.
2. Verify the hash if you want (`Get-FileHash` in PowerShell).
3. Quit DogeGo from the tray (or let Setup wait for the flush).
4. Run the Setup. Upgrading keeps Start Menu shortcuts, your sign-in autostart choice, and your data folder.
5. Start DogeGo if Setup did not already start it.
6. Hard-refresh the dashboard.

---

## Windows / macOS / Linux (portable binary)

You run `dogego` / `dogego.exe` from a folder you own (not Program Files / not a `.deb` system path).

1. Banner or Settings → **Check now**.
2. **Download binary** → file lands in `<datadir>/updates/`.
3. **Install update** → DogeGo verifies SHA256, stops, replaces the binary (`-replacetarget`), and restarts.
4. Hard-refresh the browser.

If the install folder is not writable (for example `/usr/bin` from apt), in-app Install is refused. Use the package steps below.

---

## macOS (`.dmg`)

In-app self-update of `/Applications/DogeGo.app` is not used for the drag-and-drop DMG layout.

1. Download the new `DogeGo-<version>-mac-*.dmg` from GitHub Releases.
2. Quit DogeGo from the menu bar.
3. Open the DMG and replace **Applications → DogeGo**.
4. Launch DogeGo again. Data under your DogeGo data directory is unchanged.
5. Hard-refresh the dashboard.

The dashboard still notifies you that a newer GitHub release exists and links to the release page.

---

## Linux (`.deb` / `.rpm`)

1. Download the matching package from GitHub Releases.
2. Install with your package manager, for example:
   - `sudo apt install ./dogego_<version>_amd64.deb`
   - `sudo dnf install ./dogego-<version>.x86_64.rpm`
3. Restart DogeGo (`dogego` or the desktop entry).
4. Hard-refresh the dashboard.

AppImage users: download the new `.AppImage`, `chmod +x`, replace the old file (keep the same path if you use autostart).

---

## CLI checks

```text
dogego version              # current build; may note a newer release
dogego version -check       # query GitHub now (exit 2 if an update exists)
dogego version -json        # machine-readable version + update fields
```

Scripts: `scripts/check_update.ps1` / `check_update.sh`, and optional daily schedules in `scripts/schedule_update_check.*`.

---

## After every upgrade

1. Confirm **Settings → Software updates** shows the new version.
2. Hard-refresh the dashboard (**Ctrl+Shift+R** / **Cmd+Shift+R**).
3. If the wallet is encrypted, unlock it as usual. Keys and chain data were not wiped.

---

## Related docs

- [PACKAGING.md](PACKAGING.md) - how releases and installers are built
- [OPERATOR.md](OPERATOR.md) - Auto-update summary and ops flags
- [SECURITY.md](SECURITY.md) - threat model (update checks are HTTPS to GitHub)
- Dashboard **Docs** tab (same guides) and [dogego.org/guide/](https://dogego.org/guide/)
