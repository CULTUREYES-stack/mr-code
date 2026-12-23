#!/bin/sh
set -eu
INSTALL_DIR=${MRCODE_INSTALL_DIR:-"${HOME}/.local/bin"}
# Schedules would go on starting a program that is gone.
for f in "$HOME"/Library/LaunchAgents/ae.cultureyes.mrcode.*.plist; do
  [ -e "$f" ] || continue
  launchctl bootout "gui/$(id -u)/$(basename "$f" .plist)" >/dev/null 2>&1 || true
  rm -f "$f"
  printf 'Stopped the schedule %s\n' "$(basename "$f" .plist)"
done
for f in "$HOME"/.config/systemd/user/mrcode-*.timer; do
  [ -e "$f" ] || continue
  systemctl --user disable --now "$(basename "$f")" >/dev/null 2>&1 || true
  rm -f "$f" "${f%.timer}.service"
  printf 'Stopped the schedule %s\n' "$(basename "$f" .timer)"
done
if [ -e "$INSTALL_DIR/mrcode" ]; then
  rm -f "$INSTALL_DIR/mrcode" "$INSTALL_DIR/mrcode.old"
  printf 'Removed %s/mrcode (configuration and project files were not touched)\n' "$INSTALL_DIR"
else
  printf 'No mrcode executable found at %s/mrcode\n' "$INSTALL_DIR"
fi
