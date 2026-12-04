#!/usr/bin/env bash
# Stage the same checksum-pinned framework for Nightly and the release build.
set -euo pipefail

destination=$1
version=2.10.1
checksum=1a856d2a9edb8e628de88121d7be04cf0e2167f8641650b78fca00b14244cf27
mkdir -p "$destination"
archive="$destination/Sparkle-$version.tar.xz"
curl -fsSL --retry 3 "https://github.com/sparkle-project/Sparkle/releases/download/$version/Sparkle-$version.tar.xz" -o "$archive"
printf '%s  %s\n' "$checksum" "$archive" | shasum -a 256 --check
tar -xJf "$archive" -C "$destination"
test -r "$destination/Sparkle.framework/Versions/B/Sparkle"
