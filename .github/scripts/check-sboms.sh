#!/usr/bin/env bash
# Checks that the SBOMs of a release, or of a snapshot of one, are complete.
# Run it from the root of the repository, after GoReleaser.
#
# Each archive, the source archive and the dashboard have an SBOM. It has to be
# about that very file, by its name and checksum, and to list exactly what went
# into it, versions included, according to someone other than Syft: Go's own
# record in the binary, go.mod, npm's lock file, and the workflows. The packages
# named here have to be listed whatever those say, so that nothing passes
# because both sides came out empty.
#
# release.yml names the archives one by one to attest their SBOMs. It is
# compared with what was built, because a release whose workflow lacks one can
# only be repaired with a new tag.
#
# npm's lock file also says which packages are needed for development only, and
# Syft and this script both leave those out. That none of them is in the
# dashboard after all is for web/build.mjs to check, which bundles it.
set -euo pipefail

# Every problem is reported before the step fails.
failed=0
fail() {
  echo "::error::$1"
  failed=1
}

# check <SBOM> <file it is about> <name@version of all that is in the
# file> <names that have to be listed> [<name@version that may be too>]
# The lists have one entry a line.
check() {
  local sbom=$1 file=$2 packages=$3 names=$4 allowed=${5:-} digest problems problem
  if [ ! -f "$file" ]; then
    fail "$file is missing."
  fi
  if [ ! -s "dist/$sbom" ]; then
    fail "$sbom is missing or empty."
  fi
  if [ ! -f "$file" ] || [ ! -s "dist/$sbom" ]; then
    return
  fi
  digest=$(sha256sum "$file" | cut -d ' ' -f 1)
  if ! problems=$(jq -rs --arg file "${file##*/}" --arg digest "$digest" \
    --arg packages "$packages" --arg names "$names" --arg allowed "$allowed" '
    def lines: split("\n") | map(select(. != ""));
    def is_file: .name == $file and any(.checksums[]?; .checksumValue == $digest);
    if length != 1 then "is not one JSON document"
    elif .[0] | .spdxVersion != "SPDX-2.3" or .name != $file or (any(.packages[]?; is_file) | not)
    then "is not an SPDX 2.3 document about \($file)"
    else
      [.[0].packages[] | select(is_file | not)] as $listed
      | ($listed | map("\(.name)@\(.versionInfo)")) as $entries
      | (($packages | lines) - $entries | unique[] | "does not list \(.)"),
        ($entries - ($packages | lines) - ($allowed | lines) | unique[] | "lists \(.), which is not in \($file)"),
        (($names | lines) - ($listed | map(.name)) | unique[] | "has no version of \(.)")
    end
  ' "dist/$sbom"); then
    problems='cannot be read'
  fi
  if [ -n "$problems" ]; then
    while IFS= read -r problem; do
      fail "$sbom $problem."
    done <<< "$problems"
  fi
}

release=loadline_$(jq -er .version dist/metadata.json)
modules=$'golang.org/x/sys\ngithub.com/tidwall/gjson\nmodernc.org/sqlite\nstdlib'
npm=$'preact\n@preact/signals\n@preact/signals-core\n@fontsource/inter\n@fontsource/jetbrains-mono'

archives=$(jq -r '.[] | select(.type == "Archive") | .name' dist/artifacts.json)
if [ -z "$archives" ]; then
  fail 'GoReleaser built no archive.'
fi
for archive in $archives; do
  binary=${RUNNER_TEMP:-/tmp}/loadline.exe
  allowed=
  case $archive in
    *.zip)
      unzip -p "dist/$archive" loadline.exe > "$binary" || fail "$archive has no loadline.exe."
      # Syft adds this one from the version resource that it looks for in
      # every Windows program.
      allowed=loadline@UNKNOWN
      ;;
    *) tar -xzOf "dist/$archive" loadline > "$binary" || fail "$archive has no loadline." ;;
  esac
  # The first line ends in the version of Go, which is that of its
  # standard library.
  built=$(go version -m "$binary" | awk '
    NR == 1 { print "stdlib@" $NF }
    $1 == "mod" || $1 == "dep" { print $2 "@" $3 }') || fail "Go finds no record of the modules in $archive."
  check "$archive.sbom.json" "dist/$archive" "$built" "$modules" "$allowed"
done

# npm's root entry is the dashboard itself.
locked=$(jq -r '
  .packages | to_entries[] | select(.value.dev | not)
  | "\(.value.name // (.key | sub("^.*node_modules/"; "")))@\(.value.version)"
' web/package-lock.json)
dashboard=${release}_dashboard.sbom.json
check "$dashboard" web/package-lock.json "$locked" "$npm"
# The tools that build and test the dashboard are not part of it,
# wherever package.json has them.
tools=$(grep -E '^(vitest|vite|@playwright/test)@' <<< "$locked" || true)
if [ -n "$tools" ]; then
  fail "$dashboard lists ${tools//$'\n'/ and }, which only builds or tests the dashboard."
fi

# The source archive holds go.mod, the lock file and the workflows.
required=$(go mod edit -json | jq -r '.Require[] | "\(.Path)@\(.Version)"')
actions=$(sed -nE '
  s/^[- ]*uses: ([^@ ]+)@[0-9a-f]{40} # (v[0-9.]+)$/\1@\2/p
  s/^[- ]*uses: (\.[^@ ]+)$/\1@UNKNOWN/p' .github/workflows/*.yml)
source=${release}_source.tar.gz
check "$source.sbom.json" "dist/$source" "$required"$'\n'"$locked"$'\n'"$actions" "${modules%$'\n'stdlib}"$'\n'"$npm"

# Each archive has its own SBOM attested, and the dashboard's if a binary is in
# it. The steps of release.yml are read as pairs of an archive and an SBOM, with
# the patterns of the dashboard's step filled in from dist.
wanted="dist/$source dist/$source.sbom.json"
for archive in $archives; do
  wanted+=$'\n'"dist/$archive dist/$archive.sbom.json"$'\n'"dist/$archive dist/$dashboard"
done
attested=$(awk -v prefix="dist/$release" '
  { sub(/[$][{][{] steps\.files\.outputs\.prefix [}][}]/, prefix) }
  $1 == "subject-path:" { subjects = $2 == "|" ? "" : $2; next }
  $1 == "sbom-path:" { print $2, subjects; subjects = "" }
  { subjects = subjects " " $1 }' .github/workflows/release.yml |
  while read -r sbom subjects; do
    for archive in $subjects; do echo "$archive $sbom"; done
  done)
while read -r archive sbom; do
  fail "release.yml has no step that attests $sbom for $archive."
done < <(grep -Fxv -e "$attested" <<< "$wanted")
while read -r archive sbom; do
  fail "release.yml attests $sbom for $archive, which is not built or has another SBOM."
done < <(grep -Fxv -e "$wanted" -e '' <<< "$attested")

# Nothing may lie in dist that no check above is about, and checksums.txt has
# to name all that is there.
expected=$dashboard
for archive in $archives "$source"; do
  expected+=$'\n'$archive$'\n'$archive.sbom.json
done
unknown=$(find dist -maxdepth 1 \( -name '*.zip' -o -name '*.tar.gz' -o -name '*.sbom.json' \) -printf '%f\n' |
  grep -Fxv -e "$expected" || true)
for file in $unknown; do
  fail "$file is not expected in dist."
done
for file in $expected; do
  if [ -f "dist/$file" ] && ! awk -v name="$file" '$2 == name { found = 1 } END { exit !found }' dist/checksums.txt; then
    fail "checksums.txt does not name $file."
  fi
done
if ! (cd dist && sha256sum --check --strict --quiet checksums.txt); then
  fail 'checksums.txt does not match the files it names.'
fi
if [ "$failed" -eq 0 ]; then
  echo "All $(grep -c '\.sbom\.json$' <<< "$expected") SBOMs are complete."
fi
exit "$failed"
