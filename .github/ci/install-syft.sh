#!/usr/bin/env bash
set -euo pipefail
SYFT_VERSION=1.58.0
SYFT_SHA256=8bf6b1b9f1cd0b9eaca595f8f4b45f5d2815850a5b0f78d31fac0023772d24e8
cd "$RUNNER_TEMP"
archive="syft_${SYFT_VERSION}_linux_amd64.tar.gz"
curl --fail --silent --show-error --location --retry 3 \
  "https://github.com/anchore/syft/releases/download/v$SYFT_VERSION/$archive" -o "$archive"
echo "$SYFT_SHA256  $archive" | sha256sum --check --strict
mkdir -p syft-bin
tar -xzf "$archive" -C syft-bin syft
echo "$RUNNER_TEMP/syft-bin" >> "$GITHUB_PATH"
echo "SYFT_CHECK_FOR_APP_UPDATE=false" >> "$GITHUB_ENV"
