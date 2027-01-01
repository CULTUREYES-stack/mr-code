#!/bin/sh
set -eu

REPO=${MRCODE_REPOSITORY:-CULTUREYES-stack/mr-code}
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
  RELEASE_URL="https://github.com/${REPO}/releases/latest/download"
else
  VERSION="v${VERSION#v}"
  RELEASE_URL="https://github.com/${REPO}/releases/download/${VERSION}"
fi
RAW="https://raw.githubusercontent.com/${REPO}/main"
ARCHIVE_NAME="mrcode_${OS}_${ARCH}.tar.gz"
sum_of() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | awk '{print $1}'
  else shasum -a 256 "$1" | awk '{print $1}'; fi
}

TMP=$(mktemp -d)
STAGED=
trap 'rm -rf "$TMP"; if [ -n "$STAGED" ]; then rm -f "$STAGED"; fi' EXIT
trap 'exit 1' HUP INT TERM
curl --connect-timeout 15 --max-time 30 -fsSL "$RELEASE_URL/checksums.txt" -o "$TMP/checksums.txt"
if curl --connect-timeout 15 --max-time 30 -fsSL "$RELEASE_URL/checksums.txt.sig" -o "$TMP/checksums.txt.sig" 2>/dev/null; then
  curl --connect-timeout 15 --max-time 30 -fsSL "$RAW/scripts/release-cert.pem" -o "$TMP/release-cert.pem" || { echo "mrcode installer: release signing certificate could not be fetched" >&2; exit 1; }
  openssl x509 -in "$TMP/release-cert.pem" -pubkey -noout > "$TMP/release-key.pem" 2>/dev/null || { echo "mrcode installer: release signing certificate could not be read" >&2; exit 1; }
  openssl dgst -sha256 -verify "$TMP/release-key.pem" -signature "$TMP/checksums.txt.sig" "$TMP/checksums.txt" >/dev/null 2>&1 || { echo "mrcode installer: checksums signature verification failed" >&2; exit 1; }
else
  curl --connect-timeout 15 --max-time 30 -fsSL "$RAW/scripts/checksums.pin" -o "$TMP/checksums.pin" || { echo "mrcode installer: release checksums pin could not be fetched" >&2; exit 1; }
  if [ "$VERSION" = latest ]; then
    PIN=$(awk '!/^#/ && NF == 2 {h=$2} END {print h}' "$TMP/checksums.pin")
  else
    PIN=$(awk -v tag="$VERSION" '$1 == tag {print $2; exit}' "$TMP/checksums.pin")
  fi
  ACTUAL=$(sum_of "$TMP/checksums.txt")
  [ -n "$PIN" ] && [ "$PIN" = "$ACTUAL" ] || { echo "mrcode installer: checksums pin verification failed" >&2; exit 1; }
fi
EXPECTED=$(awk -v name="$ARCHIVE_NAME" '$2 == name || $2 == "*" name {print $1; exit}' "$TMP/checksums.txt")
curl --connect-timeout 15 --max-time 180 -fsSL "$RELEASE_URL/$ARCHIVE_NAME" -o "$TMP/$ARCHIVE_NAME"
ACTUAL=$(sum_of "$TMP/$ARCHIVE_NAME")
[ -n "$EXPECTED" ] && [ "$EXPECTED" = "$ACTUAL" ] || { echo "mrcode installer: checksum verification failed" >&2; exit 1; }
tar -xzf "$TMP/$ARCHIVE_NAME" -C "$TMP"
[ -x "$TMP/mrcode" ] || { echo "mrcode installer: release archive did not contain executable mrcode" >&2; exit 1; }

mkdir -p "$INSTALL_DIR"
STAGED=$(mktemp "$INSTALL_DIR/.mrcode.XXXXXXXX")
install -m 0755 "$TMP/mrcode" "$STAGED"
# macOS kills binaries with a broken signature (SIGKILL/137) after copy/extract;
# re-sign ad-hoc so the staged binary runs for the smoke test and in place.
if [ "$(uname -s)" = "Darwin" ]; then
  codesign --force --sign - "$STAGED" >/dev/null 2>&1 || true
fi
INSTALLED_VERSION=$("$STAGED" --version)
case "$INSTALLED_VERSION" in
  "mrcode "[0-9]*) ;;
  *) echo "mrcode installer: downloaded executable did not identify itself" >&2; exit 1 ;;
esac
# The phone remote (Nod) is built into mrcode: a build without it is refused
# before anything is installed.
NOD_VERSION=$("$STAGED" nod-daemon --version 2>/dev/null || true)
case "$NOD_VERSION" in
  "mrcode nod "*) ;;
  *) echo "mrcode installer: downloaded executable has no phone remote built in" >&2; exit 1 ;;
esac
if [ "${MRCODE_UPDATE:-0}" = 1 ] || [ -x "$INSTALL_DIR/mrcode" ]; then ACTION=Updated; else ACTION=Installed; fi
[ ! -d "$INSTALL_DIR/mrcode" ] || { echo "mrcode installer: executable path is a directory" >&2; exit 1; }
BACKUP=
if [ -f "$INSTALL_DIR/mrcode" ]; then
  BACKUP=$(mktemp "$INSTALL_DIR/.mrcode-previous.XXXXXXXX")
  cp -p "$INSTALL_DIR/mrcode" "$BACKUP" || { rm -f "$BACKUP"; echo "mrcode installer: could not back up the current version" >&2; exit 1; }
fi
mv -f "$STAGED" "$INSTALL_DIR/mrcode" || { [ -z "$BACKUP" ] || rm -f "$BACKUP"; echo "mrcode installer: could not write $INSTALL_DIR/mrcode" >&2; exit 1; }
STAGED=
if ! "$INSTALL_DIR/mrcode" --version >/dev/null 2>&1; then
  if [ -z "$BACKUP" ]; then
    rm -f "$INSTALL_DIR/mrcode"
    echo "mrcode installer: the program did not start from $INSTALL_DIR; nothing was installed" >&2
  elif mv -f "$BACKUP" "$INSTALL_DIR/mrcode"; then
    echo "Update failed, rolled back to previous version." >&2
  else
    echo "Update failed and the previous version could not be put back; it is kept at $BACKUP" >&2
  fi
  exit 1
fi
[ -z "$BACKUP" ] || rm -f "$BACKUP"
printf '%s\n' "$INSTALLED_VERSION"
printf '%s Mr. Code at %s/mrcode\n' "$ACTION" "$INSTALL_DIR"
case ":${PATH}:" in *":${INSTALL_DIR}:"*) ;; *) printf 'Add this to your shell profile: export PATH="%s:$PATH"\n' "$INSTALL_DIR" ;; esac
