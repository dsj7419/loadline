#!/usr/bin/env bash
# Checks, before a release is published, that each archive in dist has an
# attested SBOM of its own, asking as docs/how-it-works.md tells people to. Needs
# GITHUB_REPOSITORY, and GH_TOKEN with the right to read attestations.
set -euo pipefail

# Prints the names of the attested SBOMs that are about an archive.
attested() {
  gh attestation verify "$1" --repo "$GITHUB_REPOSITORY" \
    --predicate-type https://spdx.dev/Document/v2.3 \
    --format json --jq '.[].verificationResult.statement.predicate.name'
}

errors=${RUNNER_TEMP:-/tmp}/gh-errors
for archive in dist/*.zip dist/*.tar.gz; do
  name=${archive##*/}
  found=
  # Just over a minute in all.
  for delay in 0 2 5 10 20 30; do
    sleep "$delay"
    status=0
    names=$(attested "$archive" 2> "$errors") || status=$?
    cat "$errors" >&2
    # An SBOM carries the name of the file it was made from.
    if [ "$status" -eq 0 ] && grep -Fxq -e "$name" <<< "$names"; then
      found=yes
      break
    fi
  done
  if [ -z "$found" ]; then
    # gh fails as well when it finds nothing, so only its message tells that
    # from a problem of its own.
    if [ "$status" -ne 0 ] && ! grep -Eqi 'HTTP 404|no attestations found' "$errors"; then
      echo "::error::gh failed (exit $status), so nothing is known about the SBOM of $name: $(xargs -d '\n' < "$errors")"
      exit 1
    fi
    names=${names//$'\n'/, }
    echo "::error::$name has no attested SBOM of its own. Found: ${names:-none}."
    exit 1
  fi
  echo "$name: verified"
done
