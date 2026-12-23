#!/usr/bin/env bash
set -euo pipefail

script_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
tmp=$(mktemp -d "${TMPDIR:-/tmp}/roscope-hygiene.XXXXXX")
trap 'rm -rf "$tmp"' EXIT

# The fixture uses unsigned local commits. GitHub push metadata belongs to
# the outer checkout and would enable signature checks for the fixture.
unset GITHUB_EVENT_NAME GITHUB_REF

git -C "$tmp" init -q -b main
git -C "$tmp" config user.name Test
git -C "$tmp" config user.email test@example.invalid
git -C "$tmp" config commit.gpgsign false
git -C "$tmp" commit --allow-empty -q -m 'initial commit'
(cd "$tmp" && "$script_dir/check_commit_hygiene.sh" --range HEAD)
git -C "$tmp" commit --allow-empty -q -m $'bad attribution\n\nGenerated with Codex'
if (cd "$tmp" && "$script_dir/check_commit_hygiene.sh" --range HEAD); then
  echo 'AI attribution was accepted' >&2
  exit 1
fi
echo 'commit hygiene tests passed'
