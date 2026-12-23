#!/bin/sh

# Wait for CI on main for an exact source commit.
release_wait_for_ci() {
  if [ "$#" -ne 2 ]; then
    echo "usage: release_wait_for_ci <repository> <commit>" >&2
    return 2
  fi
  release_repository=$1
  release_commit=$2
  release_ci_event=${RELEASE_CI_EVENT:-push}
  case "$release_ci_event" in
    push) ;;
    workflow_dispatch)
      if ! release_commit_verified=$(gh api "repos/$release_repository/commits/$release_commit" \
        --jq '.commit.verification.verified') || [ "$release_commit_verified" != true ]; then
        echo "::error::Manually dispatched CI requires a verified signature on commit $release_commit."
        return 1
      fi
      ;;
    *) echo "::error::Unsupported CI trigger $release_ci_event."; return 2 ;;
  esac
  release_timeout_seconds=${RELEASE_CI_TIMEOUT_SECONDS:-1740}
  release_poll_seconds=${RELEASE_CI_POLL_SECONDS:-15}
  release_max_attempts=${RELEASE_CI_MAX_ATTEMPTS:-}
  release_deadline=$(( $(date +%s) + release_timeout_seconds ))
  release_attempt=0
  while [ "$(date +%s)" -lt "$release_deadline" ]; do
    release_attempt=$((release_attempt + 1))
    if ! release_run=$(gh api --method GET "repos/$release_repository/actions/workflows/ci.yml/runs" \
      -f event="$release_ci_event" -f branch=main -f head_sha="$release_commit" -F per_page=1 \
      --jq '.workflow_runs[0] // empty | [.status, (.conclusion // "pending"), .html_url] | @tsv'); then
      echo "::error::Unable to query CI runs for $release_commit."
      return 1
    fi
    if [ -z "$release_run" ]; then
      echo "Waiting for a $release_ci_event CI run on main for $release_commit."
    else
      release_old_ifs=$IFS
      IFS="$(printf '\t')"
      read -r release_status release_conclusion release_url <<EOF
$release_run
EOF
      IFS=$release_old_ifs
      if [ "$release_status" = completed ]; then
        if [ "$release_conclusion" = success ]; then
          echo "CI passed for $release_commit: $release_url"
          return 0
        fi
        echo "::error::CI ended with $release_conclusion for $release_commit: $release_url"
        return 1
      fi
      echo "CI is $release_status for $release_commit: $release_url"
    fi
    if [ -n "$release_max_attempts" ] && [ "$release_attempt" -ge "$release_max_attempts" ]; then
      echo "::error::Timed out waiting for CI for $release_commit."
      return 1
    fi
    sleep "$release_poll_seconds"
  done
  echo "::error::Timed out waiting for CI for $release_commit."
  return 1
}

release_verify_tag_commit() {
  if [ "$#" -ne 3 ]; then
    echo "usage: release_verify_tag_commit <repository> <tag> <expected-commit>" >&2
    return 2
  fi
  release_repository=$1
  release_tag=$2
  release_expected_commit=$3
  if ! release_current_commit=$(gh api "repos/$release_repository/commits/refs/tags/$release_tag" --jq .sha); then
    echo "::error::Unable to resolve tag $release_tag before upload."
    return 1
  fi
  if [ "$release_current_commit" != "$release_expected_commit" ]; then
    echo "::error::Tag $release_tag moved from $release_expected_commit to $release_current_commit. Rerun the release workflow."
    return 1
  fi
}

# GitHub's release attestation is tied to a signed annotated tag. A lightweight
# tag cannot carry the verified signature required by the updater.
release_verify_tag_signature() {
  if [ "$#" -ne 2 ]; then
    echo "usage: release_verify_tag_signature <repository> <tag>" >&2
    return 2
  fi
  release_repository=$1
  release_tag=$2
  if ! release_tag_ref=$(gh api "repos/$release_repository/git/ref/tags/$release_tag" \
    --jq '.object | [.type, .sha] | @tsv'); then
    echo "::error::Unable to resolve tag $release_tag before building."
    return 1
  fi
  release_old_ifs=$IFS
  IFS="$(printf '\t')"
  read -r release_tag_type release_tag_object <<EOF
$release_tag_ref
EOF
  IFS=$release_old_ifs
  if [ "$release_tag_type" != tag ] || [ -z "$release_tag_object" ]; then
    echo "::error::Release tag $release_tag is not an annotated tag."
    return 1
  fi
  if ! release_tag_verified=$(gh api "repos/$release_repository/git/tags/$release_tag_object" \
    --jq '.verification.verified'); then
    echo "::error::Unable to verify the signature for release tag $release_tag."
    return 1
  fi
  if [ "$release_tag_verified" != true ]; then
    echo "::error::Release tag $release_tag has no verified GitHub signature."
    return 1
  fi
}
