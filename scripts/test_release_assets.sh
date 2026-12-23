#!/usr/bin/env bash
set -euo pipefail

script_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
# shellcheck source=release_assets.sh
. "$script_dir/release_assets.sh"
checker="$script_dir/check_release_assets.sh"
fixture=$(mktemp -d)
trap 'rm -rf "$fixture"' EXIT HUP INT TERM
write_checksum() {
  local directory=${1%/*} name=${1##*/}
  (
    cd "$directory"
    if command -v sha256sum >/dev/null 2>&1; then
      sha256sum "$name"
    else
      shasum -a 256 "$name"
    fi > "$name.sha256"
  )
}
make_fixture() {
  local mode=${1:-false}
  rm -rf "$fixture"
  mkdir -p "$fixture"
  while IFS= read -r target; do
    local goos=${target%%/*} goarch=${target##*/} raw
    raw=$(release_target_asset "$target")
    printf 'roscope fixture %s\n' "$target" > "$fixture/$raw"
    write_checksum "$fixture/$raw"
    if [[ "$goos" != windows ]]; then
      gzip -9 -n -c "$fixture/$raw" > "$fixture/$raw.gz"
      write_checksum "$fixture/$raw.gz"
      if release_target_has_xz "$goos"; then xz -9 -T1 -c "$fixture/$raw" > "$fixture/$raw.xz"; write_checksum "$fixture/$raw.xz"; fi
    else
      local stage archive
      stage=$(mktemp -d)
      archive="$fixture/roscope-$goos-$goarch.zip"
      cp "$fixture/$raw" "$stage/roscope.exe"
      (cd "$stage" && zip -q -X "$archive" roscope.exe)
      rm -rf "$stage"
      write_checksum "$archive"
    fi
  done < <(ALL_PLATFORMS="$mode" bash "$script_dir/build.sh" --list-targets)
}
expect_failure() {
  local expected=$1 output
  if output=$(ALL_PLATFORMS=false bash "$checker" "$fixture" 2>&1); then echo "expected failure for $expected" >&2; exit 1; fi
  case "$output" in *"$expected"*) ;; *) echo "$output" >&2; exit 1 ;; esac
}

# Validate default 7-target core release matrix (34 files).
make_fixture false
asset_output=$(ALL_PLATFORMS=false bash "$checker" "$fixture")
grep -Fq 'release asset contract passed (34 files)' <<< "$asset_output"
auto_output=$(ALL_PLATFORMS=auto bash "$checker" "$fixture")
grep -Fq 'release asset contract passed (34 files)' <<< "$auto_output"

# Validate opt-in 17-target all-platforms release matrix (88 files).
make_fixture true
all_output=$(ALL_PLATFORMS=true bash "$checker" "$fixture")
grep -Fq 'release asset contract passed (88 files)' <<< "$all_output"
auto_all_output=$(ALL_PLATFORMS=auto bash "$checker" "$fixture")
grep -Fq 'release asset contract passed (88 files)' <<< "$auto_all_output"

# Negative cases against the default core matrix.
make_fixture false; rm "$fixture/roscope-linux-amd64.xz" "$fixture/roscope-linux-amd64.xz.sha256"; expect_failure roscope-linux-amd64.xz
make_fixture false; printf unexpected > "$fixture/stray.txt"; expect_failure stray.txt
make_fixture false; printf '%064d  roscope-linux-amd64\n' 0 > "$fixture/roscope-linux-amd64.sha256"; expect_failure roscope-linux-amd64.sha256
make_fixture false; printf corrupt > "$fixture/roscope-linux-amd64.gz"; write_checksum "$fixture/roscope-linux-amd64.gz"; expect_failure roscope-linux-amd64.gz
make_fixture false
stage=$(mktemp -d)
cp "$fixture/roscope-windows-amd64.exe" "$stage/roscope.exe"
printf extra > "$stage/extra.txt"
(cd "$stage" && zip -q -X "$fixture/roscope-windows-amd64.zip" roscope.exe extra.txt)
rm -rf "$stage"
write_checksum "$fixture/roscope-windows-amd64.zip"
expect_failure roscope-windows-amd64.zip
echo 'release asset checker regression tests passed'
