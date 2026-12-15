#!/bin/sh
set -eu
INSTALL_DIR=${MRCODE_INSTALL_DIR:-"${HOME}/.local/bin"}
if [ -e "$INSTALL_DIR/mrcode" ]; then
  rm -f "$INSTALL_DIR/mrcode" "$INSTALL_DIR/mrcode.old"
  printf 'Removed %s/mrcode (configuration and project files were not touched)\n' "$INSTALL_DIR"
else
  printf 'No mrcode executable found at %s/mrcode\n' "$INSTALL_DIR"
fi
