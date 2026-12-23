#!/bin/sh
set -eu

script_dir=$(dirname "$0")
script_dir=$(cd "$script_dir" && pwd)
helpers="$script_dir/release_helpers.sh"
fake_dir=$(mktemp -d)
trap 'rm -rf "$fake_dir"' 0 1 2 15
cat > "$fake_dir/gh" <<'EOF'
#!/bin/sh
case "${GH_FAKE_SCENARIO:-}" in
ci-success)
  case "$*" in *event=push*branch=main*head_sha=expected-commit*) ;; *) exit 2 ;; esac
  printf 'completed\tsuccess\thttps://example.test/ci/1\n' ;;
ci-manual-success)
  case "$*" in
    *repos/example/repo/commits/expected-commit*) printf true ;;
    *event=workflow_dispatch*branch=main*head_sha=expected-commit*)
      printf 'completed\tsuccess\thttps://example.test/ci/manual\n' ;;
    *) exit 2 ;;
  esac ;;
ci-manual-unsigned) printf false ;;
ci-failure) printf 'completed\tfailure\thttps://example.test/ci/2\n' ;;
ci-missing) : ;;
tag-moved) printf '%s\n' new-commit ;;
tag-stable) printf '%s\n' expected-commit ;;
tag-lightweight) printf 'commit\tlightweight-object\n' ;;
tag-unsigned) case "$*" in *git/ref/tags/*) printf 'tag\tunsigned-object\n' ;; *) printf false ;; esac ;;
tag-verified) case "$*" in *git/ref/tags/*) printf 'tag\tverified-object\n' ;; *) printf true ;; esac ;;
*) echo "unknown fake scenario" >&2; exit 2 ;;
esac
EOF
chmod +x "$fake_dir/gh"
run_wait() {
  PATH="$fake_dir:$PATH" GH_FAKE_SCENARIO=$1 RELEASE_CI_EVENT=${2:-push} RELEASE_CI_TIMEOUT_SECONDS=30 RELEASE_CI_POLL_SECONDS=0 RELEASE_CI_MAX_ATTEMPTS=${RELEASE_CI_MAX_ATTEMPTS:-} \
    sh -c '. "$1"; release_wait_for_ci "$2" "$3"' sh "$helpers" example/repo expected-commit
}
run_wait ci-success | grep -Fq 'CI passed for expected-commit'
run_wait ci-manual-success workflow_dispatch | grep -Fq 'CI passed for expected-commit'
if run_wait ci-manual-unsigned workflow_dispatch >/dev/null 2>&1; then exit 1; fi
if run_wait ci-success pull_request >/dev/null 2>&1; then exit 1; fi
if run_wait ci-failure >/dev/null 2>&1; then exit 1; fi
RELEASE_CI_MAX_ATTEMPTS=1; export RELEASE_CI_MAX_ATTEMPTS
if run_wait ci-missing >/dev/null 2>&1; then exit 1; fi
unset RELEASE_CI_MAX_ATTEMPTS
PATH="$fake_dir:$PATH" GH_FAKE_SCENARIO=tag-stable sh -c '. "$1"; release_verify_tag_commit "$2" "$3" "$4"' sh "$helpers" example/repo v1.2.3 expected-commit
if PATH="$fake_dir:$PATH" GH_FAKE_SCENARIO=tag-moved sh -c '. "$1"; release_verify_tag_commit "$2" "$3" "$4"' sh "$helpers" example/repo v1.2.3 expected-commit >/dev/null 2>&1; then exit 1; fi
if PATH="$fake_dir:$PATH" GH_FAKE_SCENARIO=tag-lightweight sh -c '. "$1"; release_verify_tag_signature "$2" "$3"' sh "$helpers" example/repo v1.2.3 >/dev/null 2>&1; then exit 1; fi
if PATH="$fake_dir:$PATH" GH_FAKE_SCENARIO=tag-unsigned sh -c '. "$1"; release_verify_tag_signature "$2" "$3"' sh "$helpers" example/repo v1.2.3 >/dev/null 2>&1; then exit 1; fi
PATH="$fake_dir:$PATH" GH_FAKE_SCENARIO=tag-verified sh -c '. "$1"; release_verify_tag_signature "$2" "$3"' sh "$helpers" example/repo v1.2.3
echo 'release helper regression tests passed'
