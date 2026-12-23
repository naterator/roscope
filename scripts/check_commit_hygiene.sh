#!/usr/bin/env bash
set -euo pipefail

usage() {
  cat >&2 <<'EOF'
usage: check_commit_hygiene.sh [--range RANGE] [--require-verified]

Checks commit messages for generated or AI attribution. Main-branch pushes
also require GitHub-verified commits when gh and the Actions token are present.
EOF
}

commit_range=
require_verified=0
explicit_range=0
while [ "$#" -gt 0 ]; do
  case "$1" in
    --range)
      [ "$#" -ge 2 ] || { usage; exit 2; }
      commit_range=$2
      explicit_range=1
      shift 2
      ;;
    --require-verified) require_verified=1; shift ;;
    *) usage; exit 2 ;;
  esac
done

event=${GITHUB_EVENT_NAME:-}
if [ "$event" = push ] && [ "${GITHUB_REF:-}" = refs/heads/main ]; then
  require_verified=1
fi

is_sha() { [[ "$1" =~ ^[0-9a-fA-F]{40}$ ]]; }
has_commit() { is_sha "$1" && git rev-parse --verify "$1^{commit}" >/dev/null 2>&1; }
require_commit() {
  has_commit "$2" || { echo "commit hygiene: $1 is not available" >&2; exit 2; }
}

if [ "$explicit_range" -eq 0 ]; then
  case "$event" in
    push)
      [ "${GITHUB_REF:-}" = refs/heads/main ] || { echo 'commit hygiene: push is not for main' >&2; exit 2; }
      require_commit GITHUB_SHA "${GITHUB_SHA:-}"
      before=${GITHUB_BEFORE:-}
      [ -n "$before" ] || { echo 'commit hygiene: GITHUB_BEFORE is required' >&2; exit 2; }
      if [ "$before" = 0000000000000000000000000000000000000000 ] || ! has_commit "$before" || ! git merge-base --is-ancestor "$before" "${GITHUB_SHA}" 2>/dev/null; then
        commit_range=${GITHUB_SHA}
      else
        require_commit GITHUB_BEFORE "$before"
        commit_range="$before..${GITHUB_SHA}"
      fi
      ;;
    pull_request)
      require_commit GITHUB_BASE_SHA "${GITHUB_BASE_SHA:-}"
      require_commit GITHUB_HEAD_SHA "${GITHUB_HEAD_SHA:-}"
      commit_range="${GITHUB_BASE_SHA}..${GITHUB_HEAD_SHA}"
      ;;
    *)
      commit_range=${GITHUB_SHA:-HEAD}
      has_commit "$commit_range" || commit_range=HEAD
      ;;
  esac
fi

commits=$(git rev-list --reverse "$commit_range") || {
  echo "commit hygiene: invalid commit range $commit_range" >&2
  exit 2
}
if [ -z "$commits" ]; then
  echo "commit hygiene: no commits in $commit_range"
  exit 0
fi
messages=$(git log --format=%B "$commit_range")
if grep -Eiq '(^|[[:space:]])co-authored-by:.*(ai assistant|anthropic|chatgpt|claude|codex|copilot|gpt([^[:alnum:]]|$)|llm|openai|language model)|generated with[[:space:]]' <<<"$messages"; then
  echo 'commit hygiene: generated or AI attribution found' >&2
  exit 1
fi

if [ "$require_verified" -eq 1 ]; then
  repository=${GITHUB_REPOSITORY:-}
  if ! command -v gh >/dev/null 2>&1 || [ -z "$repository" ] || [ -z "${GH_TOKEN:-}" ]; then
    echo 'commit hygiene: cannot check GitHub signatures' >&2
    exit 1
  fi
  failed=0
  while IFS= read -r sha; do
    verified=
    for attempt in 1 2 3; do
      if verified=$(gh api "repos/$repository/commits/$sha" --jq '.commit.verification.verified' 2>/dev/null) && [[ "$verified" == true || "$verified" == false ]]; then
        break
      fi
      verified=
      if [ "$attempt" -lt 3 ]; then
        continue
      fi
    done
    if [ "$verified" != true ]; then
      echo "commit hygiene: $sha is not GitHub-verified" >&2
      failed=1
    fi
  done <<<"$commits"
  [ "$failed" -eq 0 ] || exit 1
fi

echo "commit hygiene passed for $(wc -l <<<"$commits" | tr -d ' ') commit(s) in $commit_range"
