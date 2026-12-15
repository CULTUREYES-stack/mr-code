#!/bin/sh
# Fills the Homebrew formula and the npm package for one release.
# Usage: scripts/package.sh <version> <folder holding checksums.txt>
# Writes <folder>/mrcode.rb and <folder>/npm/ (ready for npm publish).
set -eu
version=${1#v}
dist=$2
root=$(cd "$(dirname "$0")/.." && pwd)
sums="$dist/checksums.txt"
[ -f "$sums" ] || { echo "no $sums" >&2; exit 1; }
formula=$(sed "s/VERSION/$version/" "$root/Formula/mrcode.rb")
for plat in darwin_arm64 darwin_amd64 linux_arm64 linux_amd64; do
  sum=$(awk -v f="mrcode_${plat}.tar.gz" '{n=$2; sub(/^\*/, "", n)} n == f {print $1}' "$sums")
  [ -n "$sum" ] || { echo "checksums.txt has no mrcode_${plat}.tar.gz" >&2; exit 1; }
  formula=$(printf '%s\n' "$formula" | sed "s/SHA_${plat}/$sum/")
done
printf '%s\n' "$formula" > "$dist/mrcode.rb"
rm -rf "$dist/npm"
cp -R "$root/npm" "$dist/npm"
sed "s/\"version\": \"0.0.0\"/\"version\": \"$version\"/" "$root/npm/package.json" > "$dist/npm/package.json"
cp "$root/README.md" "$root/LICENSE" "$dist/npm/"
echo "wrote $dist/mrcode.rb and $dist/npm (version $version)"
