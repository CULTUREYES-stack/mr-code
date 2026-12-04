#!/bin/sh
set -eu

REPO=${MRCODE_REPOSITORY:-culturesouq/mr-code}
VERSION=${MRCODE_VERSION:-latest}
INSTALL_DIR=${MRCODE_INSTALL_DIR:-"${HOME}/.local/bin"}

case "$(uname -s)" in
  Darwin) OS=darwin ;;
  Linux) OS=linux ;;
  *) echo "mrcode installer: unsupported operating system: $(uname -s)" >&2; exit 1 ;;
esac
case "$(uname -m)" in
  arm64|aarch64) ARCH=arm64 ;;
  x86_64|amd64) ARCH=amd64 ;;
  *) echo "mrcode installer: unsupported architecture: $(uname -m)" >&2; exit 1 ;;
esac

if [ "$VERSION" = latest ]; then
  RELEASE_URL="https://api.github.com/repos/${REPO}/releases/latest"
else
  RELEASE_URL="https://api.github.com/repos/${REPO}/releases/tags/${VERSION}"
fi
command -v curl >/dev/null 2>&1 || { echo "mrcode installer: curl is required" >&2; exit 1; }
command -v tar >/dev/null 2>&1 || { echo "mrcode installer: tar is required" >&2; exit 1; }
command -v python3 >/dev/null 2>&1 || { echo "mrcode installer: python3 is required to read release metadata" >&2; exit 1; }

command -v shasum >/dev/null 2>&1 || { echo "mrcode installer: shasum is required to verify the release" >&2; exit 1; }

TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT HUP INT TERM
curl -fsSL "$RELEASE_URL" -o "$TMP/release.json"
ASSET_URL=$(python3 - "$TMP/release.json" "$OS" "$ARCH" <<'PY'
import json, sys
with open(sys.argv[1], encoding="utf-8") as f:
    release = json.load(f)
suffix = f"_{sys.argv[2]}_{sys.argv[3]}.tar.gz"
for asset in release.get("assets", []):
    if asset.get("name", "").endswith(suffix):
        print(asset.get("browser_download_url", ""))
        break
PY
)
[ -n "$ASSET_URL" ] || { echo "mrcode installer: no release archive for ${OS}/${ARCH}" >&2; exit 1; }
curl -fsSL "$ASSET_URL" -o "$TMP/mrcode.tar.gz"
CHECKSUM_URL=$(python3 - "$TMP/release.json" <<'PYCODE'
import json, sys
with open(sys.argv[1], encoding="utf-8") as f:
    release = json.load(f)
for asset in release.get("assets", []):
    if asset.get("name") == "checksums.txt":
        print(asset.get("browser_download_url", ""))
        break
PYCODE
)
[ -n "$CHECKSUM_URL" ] || { echo "mrcode installer: release has no checksums.txt; refusing unverified install" >&2; exit 1; }
curl -fsSL "$CHECKSUM_URL" -o "$TMP/checksums.txt"
ARCHIVE_NAME=$(python3 - "$TMP/release.json" "$OS" "$ARCH" <<'PYCODE'
import json, sys
with open(sys.argv[1], encoding="utf-8") as f:
    release = json.load(f)
suffix = f"_{sys.argv[2]}_{sys.argv[3]}.tar.gz"
for asset in release.get("assets", []):
    name = asset.get("name", "")
    if name.endswith(suffix):
        print(name)
        break
PYCODE
)
[ -n "$ARCHIVE_NAME" ] || { echo "mrcode installer: could not identify release archive" >&2; exit 1; }
EXPECTED=$(awk -v name="$ARCHIVE_NAME" '$2 == name || $2 == "*" name {print $1; exit}' "$TMP/checksums.txt")
ACTUAL=$(shasum -a 256 "$TMP/mrcode.tar.gz" | awk '{print $1}')
[ -n "$EXPECTED" ] && [ "$EXPECTED" = "$ACTUAL" ] || { echo "mrcode installer: checksum verification failed" >&2; exit 1; }
tar -xzf "$TMP/mrcode.tar.gz" -C "$TMP"
[ -x "$TMP/mrcode" ] || { echo "mrcode installer: release archive did not contain executable mrcode" >&2; exit 1; }
mkdir -p "$INSTALL_DIR"
if [ "${MRCODE_UPDATE:-0}" = 1 ] || [ -x "$INSTALL_DIR/mrcode" ]; then ACTION=Updated; else ACTION=Installed; fi
install -m 0755 "$TMP/mrcode" "$INSTALL_DIR/mrcode"
INSTALLED_VERSION=$("$INSTALL_DIR/mrcode" --version 2>/dev/null || true)
printf '%s\n' "$INSTALLED_VERSION"
printf '%s Mr. Code at %s/mrcode\n' "$ACTION" "$INSTALL_DIR"
case ":${PATH}:" in *":${INSTALL_DIR}:"*) ;; *) printf 'Add this to your shell profile: export PATH="%s:$PATH"\n' "$INSTALL_DIR" ;; esac
