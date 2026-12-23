#!/bin/sh
set -eu

script_dir=$(cd "$(dirname -- "$0")" && pwd)

actual_core=$(ALL_PLATFORMS=false bash -c 'source "$1/release_assets.sh"; printf "%s\n" "${release_targets[@]}"' bash "$script_dir")
expected_core=$(printf '%s\n' \
  darwin/amd64 darwin/arm64 linux/amd64 linux/arm linux/arm64 windows/amd64 windows/arm64)

if [ "$actual_core" != "$expected_core" ]; then
  echo 'default release target matrix changed unexpectedly' >&2
  printf 'expected:\n%s\nactual:\n%s\n' "$expected_core" "$actual_core" >&2
  exit 1
fi

actual_all=$(ALL_PLATFORMS=true bash -c 'source "$1/release_assets.sh"; printf "%s\n" "${release_targets[@]}"' bash "$script_dir")
expected_all=$(printf '%s\n' \
  darwin/amd64 darwin/arm64 dragonfly/amd64 freebsd/amd64 freebsd/arm64 \
  illumos/amd64 linux/amd64 linux/arm linux/arm64 netbsd/amd64 netbsd/arm64 \
  openbsd/amd64 openbsd/arm64 plan9/amd64 solaris/amd64 windows/amd64 windows/arm64)

if [ "$actual_all" != "$expected_all" ]; then
  echo 'all-platforms release target matrix changed unexpectedly' >&2
  printf 'expected:\n%s\nactual:\n%s\n' "$expected_all" "$actual_all" >&2
  exit 1
fi

core_count=$(printf '%s\n' "$actual_core" | wc -l | tr -d ' ')
all_count=$(printf '%s\n' "$actual_all" | wc -l | tr -d ' ')
unique_count=$(printf '%s\n' "$actual_all" | sort -u | wc -l | tr -d ' ')
[ "$all_count" -eq "$unique_count" ] || { echo 'release target matrix contains duplicates' >&2; exit 1; }

supported=$(go tool dist list)
for target in $actual_all; do
  case "$target" in
    */amd64|*/arm64|linux/arm) ;;
    *) echo "release target has unsupported architecture: $target" >&2; exit 1 ;;
  esac
  printf '%s\n' "$supported" | grep -Fqx "$target" || {
    echo "release target is not supported by this Go toolchain: $target" >&2
    exit 1
  }
done

echo "release target matrix validated ($core_count default targets, $all_count total with --all-platforms)"
