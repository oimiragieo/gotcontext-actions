#!/usr/bin/env bash
# Verify the GoReleaser output before attesting and publishing a draft.
set -euo pipefail
cd "${1:-dist}"
export LC_ALL=C
files=()

for archive in *.tar.gz *.zip; do
  test -s "$archive"
  sbom="$archive.spdx.json"
  files+=("$archive" "$sbom")
  if ! jq -e '
    (.spdxVersion | startswith("SPDX-")) and
    any(.packages[].externalRefs[]?; (.referenceLocator // "") | startswith("pkg:golang/"))
  ' "$sbom" >/dev/null; then
    echo "Missing or incomplete Go dependency inventory for $archive" >&2
    exit 1
  fi
done

# Checking only entries present in the manifest would accept a missing checksum.
sha256sum "${files[@]}" | sort | diff -u <(sort checksums.txt) -
