#!/bin/sh
# Package removal cannot reach per-user sign-in entries (~/.config/systemd/user,
# ~/.config/autostart). Run "dogego autostart disable" before removing to clear them.
command -v update-desktop-database >/dev/null 2>&1 && update-desktop-database -q /usr/share/applications || true
command -v gtk-update-icon-cache >/dev/null 2>&1 && gtk-update-icon-cache -q -t -f /usr/share/icons/hicolor || true
exit 0
