#!/usr/bin/env bash
# Puts Syft, which writes the release's SBOMs, on the PATH of the steps that
# follow in a job on GitHub's linux/amd64 runner.
#
# The release job can sign and publish, so it runs no Syft but the one whose
# checksum stands here, whatever becomes of Syft's tag, its release or the
# download.
#
# Dependabot does not raise this version. Raise it by hand, and always change
# both values together. The checksum is the archive's line in the release's
# syft_<version>_checksums.txt. Check the signature of that file first, as
# https://oss.anchore.com/docs/installation/verification/ shows.
set -euo pipefail

version=1.57.2
sha256=ad92bd3ec1b94a3df01d4d0aec199afa9c42b72e86da436ff5f837914d32706b

archive=syft_${version}_linux_amd64.tar.gz
folder=$(mktemp -d "$RUNNER_TEMP/syft.XXXXXX")

if ! curl --fail --silent --show-error --location --proto '=https' --retry 3 \
  --output "$folder/$archive" \
  "https://github.com/anchore/syft/releases/download/v$version/$archive"; then
  echo "::error::$archive could not be downloaded."
  exit 1
fi
if ! echo "$sha256  $folder/$archive" | sha256sum --check --strict; then
  echo "::error::$archive does not have the checksum that $0 expects."
  exit 1
fi

mkdir "$folder/bin"
tar -xzf "$folder/$archive" -C "$folder/bin" syft
echo "$folder/bin" >> "$GITHUB_PATH"
