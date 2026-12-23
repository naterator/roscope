#!/usr/bin/env bash

# Keep the release target matrix and archive policy in one place. This file is
# sourced by build.sh, check_cross_targets.sh, and the release asset contract
# checker.
#
# Regular release builds package the 7 primary platforms below. Set
# ALL_PLATFORMS=true (or pass --all-platforms to build.sh) to also include the
# 10 extended platforms (dragonfly, freebsd, illumos, netbsd, openbsd, plan9,
# solaris).
release_core_targets=(
  darwin/amd64
  darwin/arm64
  linux/amd64
  linux/arm
  linux/arm64
  windows/amd64
  windows/arm64
)

release_all_targets=(
  darwin/amd64
  darwin/arm64
  dragonfly/amd64
  freebsd/amd64
  freebsd/arm64
  illumos/amd64
  linux/amd64
  linux/arm
  linux/arm64
  netbsd/amd64
  netbsd/arm64
  openbsd/amd64
  openbsd/arm64
  plan9/amd64
  solaris/amd64
  windows/amd64
  windows/arm64
)

case "${ALL_PLATFORMS:-false}" in
  1|true|TRUE|yes|YES)
    release_targets=("${release_all_targets[@]}")
    ;;
  *)
    release_targets=("${release_core_targets[@]}")
    ;;
esac

# Unix systems that commonly ship xz receive both compressed formats. macOS
# and Plan 9 receive gzip, while Windows receives a zip containing roscope.exe.
release_xz_operating_systems=(
  linux
  freebsd
  netbsd
  dragonfly
  illumos
  solaris
)

release_target_asset() {
  local target=$1
  local goos=${target%%/*}
  local goarch=${target##*/}
  local suffix=
  if [[ "$goos" == windows ]]; then
    suffix=.exe
  fi
  printf 'roscope-%s-%s%s\n' "$goos" "$goarch" "$suffix"
}

release_target_has_xz() {
  local goos=$1 candidate
  for candidate in "${release_xz_operating_systems[@]}"; do
    [[ "$candidate" == "$goos" ]] && return 0
  done
  return 1
}

release_target_assets() {
  local target=$1
  local goos=${target%%/*}
  local raw
  raw=$(release_target_asset "$target")
  printf '%s\n' "$raw" "$raw.sha256"
  if [[ "$goos" == windows ]]; then
    printf 'roscope-%s-%s.zip\n' "$goos" "${target##*/}"
    printf 'roscope-%s-%s.zip.sha256\n' "$goos" "${target##*/}"
    return
  fi
  printf '%s.gz\n' "$raw"
  printf '%s.gz.sha256\n' "$raw"
  if release_target_has_xz "$goos"; then
    printf '%s.xz\n' "$raw"
    printf '%s.xz.sha256\n' "$raw"
  fi
}

release_expected_asset_count() {
  local target count=0
  for target in "${release_targets[@]}"; do
    count=$((count + $(release_target_assets "$target" | wc -l)))
  done
  printf '%s\n' "$count"
}
