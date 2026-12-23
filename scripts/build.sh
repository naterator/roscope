#!/usr/bin/env bash
set -euo pipefail

list_only=0
output_dir=
while [[ "$#" -gt 0 ]]; do
  case "$1" in
    --all-platforms)
      ALL_PLATFORMS=true
      export ALL_PLATFORMS
      shift
      ;;
    --list-targets)
      list_only=1
      shift
      ;;
    *)
      if [[ -z "$output_dir" ]]; then
        output_dir=$1
        shift
      else
        printf 'unexpected argument: %s\n' "$1" >&2
        exit 2
      fi
      ;;
  esac
done

script_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
# shellcheck source=release_assets.sh
. "$script_dir/release_assets.sh"

if [[ "$list_only" -eq 1 ]]; then
  printf '%s\n' "${release_targets[@]}"
  exit 0
fi

for tool in gzip xz zip unzip; do
  command -v "$tool" >/dev/null 2>&1 || {
    printf 'release builds need %s to write compressed assets\n' "$tool" >&2
    exit 1
  }
done

write_checksum() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1"
  else
    shasum -a 256 "$1"
  fi > "$1.sha256"
}

compress_asset() {
  local goos=$1 goarch=$2 asset=$3
  if [[ "$goos" == windows ]]; then
    local archive="roscope-$goos-$goarch.zip" stage
    stage=$(mktemp -d)
    cp "$asset" "$stage/roscope.exe"
    TZ=UTC touch -t 198001010000 "$stage/roscope.exe"
    rm -f "$archive"
    (cd "$stage" && TZ=UTC zip -q -X -9 "$OLDPWD/$archive" roscope.exe)
    rm -rf "$stage"
    unzip -p "$archive" roscope.exe | cmp -s - "$asset" || {
      printf 'zip round trip failed for %s\n' "$archive" >&2
      exit 1
    }
    write_checksum "$archive"
    return
  fi
  gzip -9 -n -c "$asset" > "$asset.gz"
  gzip -dc "$asset.gz" | cmp -s - "$asset" || {
    printf 'gzip round trip failed for %s\n' "$asset.gz" >&2
    exit 1
  }
  write_checksum "$asset.gz"
  if release_target_has_xz "$goos"; then
    xz -9 -T1 -c "$asset" > "$asset.xz"
    xz -dc "$asset.xz" | cmp -s - "$asset" || {
      printf 'xz round trip failed for %s\n' "$asset.xz" >&2
      exit 1
    }
    write_checksum "$asset.xz"
  fi
}

output_dir=${output_dir:-dist}
version=${VERSION:-dev}
commit=${COMMIT:-${GITHUB_SHA:-unknown}}
build_date=${BUILD_DATE:-$(date -u +%Y-%m-%dT%H:%M:%SZ)}
mkdir -p "$output_dir"

supported_targets=$(go tool dist list)
for target in "${release_targets[@]}"; do
  grep -Fqx "$target" <<< "$supported_targets" || {
    printf 'release target is not supported by this Go toolchain: %s\n' "$target" >&2
    exit 1
  }
done

while IFS=/ read -r goos goarch; do
  asset="roscope-$goos-$goarch"
  [[ "$goos" == windows ]] && asset+=".exe"
  printf 'Building %s/%s\n' "$goos" "$goarch"
  build_env=(env CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch")
  [[ "$goos/$goarch" == linux/arm ]] && build_env+=(GOARM=7)
  "${build_env[@]}" go build -trimpath -buildvcs=false \
    -ldflags "-s -w -X main.Version=$version -X main.Commit=$commit -X main.BuildDate=$build_date" \
    -o "$output_dir/$asset" .
  (
    cd "$output_dir"
    write_checksum "$asset"
    compress_asset "$goos" "$goarch" "$asset"
  )
done < <(printf '%s\n' "${release_targets[@]}")
