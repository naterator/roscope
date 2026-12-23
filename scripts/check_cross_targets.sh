#!/usr/bin/env bash
set -euo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
# Always type-check every supported target (core + opt-in extended platforms).
ALL_PLATFORMS=true
export ALL_PLATFORMS
# shellcheck source=release_assets.sh
source "$root/scripts/release_assets.sh"

failed=0
# shellcheck disable=SC2154
for target in "${release_targets[@]}"; do
  goos=${target%/*}
  goarch=${target#*/}
  env_vars=(GOOS="$goos" GOARCH="$goarch" CGO_ENABLED=0)
  [[ "$goarch" == arm ]] && env_vars+=(GOARM=7)
  printf 'Checking %s\n' "$target"
  if ! env "${env_vars[@]}" go vet ./...; then
    printf 'type-check failed for %s\n' "$target" >&2
    failed=1
  fi
done

if [[ "$failed" -ne 0 ]]; then
  exit 1
fi
printf 'type-checked %d release targets\n' "${#release_targets[@]}"
