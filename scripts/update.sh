#!/bin/sh
# Update the existing mrcode installation to the latest published stable release.
set -eu
SCRIPT_URL="https://raw.githubusercontent.com/${MRCODE_REPOSITORY:-CULTUREYES-stack/mr-code}/main/scripts/install.sh"
command -v curl >/dev/null 2>&1 || { echo "mrcode updater: curl is required" >&2; exit 1; }
installer=$(curl -fsSL "$SCRIPT_URL")
export MRCODE_UPDATE=1
exec sh -c "$installer"
