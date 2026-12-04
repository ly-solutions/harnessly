#!/usr/bin/env bash
# Build the arm64 nightly with the same renderer and Agent as the desktop app.
set -euo pipefail

src=$(cd "$(dirname "$0")/.." && pwd)
repo=$(cd "$src/../.." && pwd)
out=$1
version=$2
mkdir -p "$out"
out=$(cd "$out" && pwd)
scratch=$(mktemp -d)
keychain=
cleanup() {
  if [ -f "$scratch/test-ca/ca.pem" ]; then
    "$src/tests/macos-test-ca.sh" remove "$scratch/test-ca" || true
  fi
  if [ -n "$keychain" ]; then security delete-keychain "$keychain"; fi
  rm -rf "$scratch"
}
trap cleanup EXIT

sparkle_version=2.10.1
sparkle_checksum=1a856d2a9edb8e628de88121d7be04cf0e2167f8641650b78fca00b14244cf27
sparkle_dir="$scratch/sparkle"
mkdir "$sparkle_dir"
curl -fsSL --retry 3 "https://github.com/sparkle-project/Sparkle/releases/download/$sparkle_version/Sparkle-$sparkle_version.tar.xz" -o "$scratch/sparkle.tar.xz"
printf '%s  %s\n' "$sparkle_checksum" "$scratch/sparkle.tar.xz" | shasum -a 256 --check
tar -xJf "$scratch/sparkle.tar.xz" -C "$sparkle_dir"
install -m 755 "$sparkle_dir/bin/generate_appcast" "$out/generate_appcast"

# Tauri treats a set but empty certificate as a certificate to import.
for var in APPLE_CERTIFICATE APPLE_CERTIFICATE_PASSWORD APPLE_SIGNING_IDENTITY APPLE_ID APPLE_PASSWORD APPLE_TEAM_ID; do
  [ -n "${!var:-}" ] || unset "$var"
done
publish=0
identity=-
if [ -n "${APPLE_CERTIFICATE:-}${APPLE_CERTIFICATE_PASSWORD:-}${APPLE_SIGNING_IDENTITY:-}${APPLE_ID:-}${APPLE_PASSWORD:-}${APPLE_TEAM_ID:-}" ]; then
  : "${APPLE_CERTIFICATE:?}" "${APPLE_CERTIFICATE_PASSWORD:?}" "${APPLE_SIGNING_IDENTITY:?}"
  : "${APPLE_ID:?}" "${APPLE_PASSWORD:?}" "${APPLE_TEAM_ID:?}"
  identity=$APPLE_SIGNING_IDENTITY
  if [ "$identity" = - ]; then
    echo "A Developer ID identity is required when the Apple signing settings are supplied." >&2
    exit 1
  fi
  keychain="$scratch/desktop.keychain-db"
  key_password=$(openssl rand -hex 32)
  security create-keychain -p "$key_password" "$keychain"
  security set-keychain-settings -lut 7200 "$keychain"
  security unlock-keychain -p "$key_password" "$keychain"
  printf '%s' "$APPLE_CERTIFICATE" | base64 -D > "$scratch/desktop.p12"
  chmod 600 "$scratch/desktop.p12"
  security import "$scratch/desktop.p12" -k "$keychain" -P "$APPLE_CERTIFICATE_PASSWORD" -T /usr/bin/codesign -T /usr/bin/security
  rm "$scratch/desktop.p12"
  security set-key-partition-list -S apple-tool:,apple:,codesign: -s -k "$key_password" "$keychain" >/dev/null
  security list-keychains -d user -s "$keychain"
  unset APPLE_CERTIFICATE APPLE_CERTIFICATE_PASSWORD key_password
  if [ -n "${SPARKLE_PUBLIC_KEY:-}" ] && [ "${SPARKLE_KEY_AVAILABLE:-}" = true ]; then
    publish=1
  fi
fi
export APPLE_SIGNING_IDENTITY=$identity

bins="$scratch/runtime"
mkdir "$bins"
(
  cd "$repo"
  CGO_ENABLED=0 go build -mod=readonly -tags webui -o "$bins/harnessly-runtime" ./cmd/runtime
  CGO_ENABLED=0 go build -mod=readonly -o "$bins/harnessly-machine" ./cmd/agent
  CGO_ENABLED=0 go build -mod=readonly -o "$bins/harnessly" ./cmd/harnessly
)
python3 - "$src" "$scratch" "$sparkle_dir" "$version" "$publish" <<'PY'
import json
import os
import plistlib
import sys
from pathlib import Path

src, scratch, sparkle = (Path(arg) for arg in sys.argv[1:4])
version, publish = sys.argv[4:6]
with (src / "Info.plist").open("rb") as f:
    info = plistlib.load(f)
if publish == "1":
    info.update(
        SUFeedURL=f"https://github.com/{os.environ['GITHUB_REPOSITORY']}/releases/download/desktop-cef-updates/appcast.xml",
        SUPublicEDKey=os.environ["SPARKLE_PUBLIC_KEY"],
        SURequireSignedFeed=True,
    )
out_plist = scratch / "Info.plist"
with out_plist.open("wb") as f:
    plistlib.dump(info, f)
(scratch / "nightly.json").write_text(json.dumps({
    "version": version,
    "bundle": {
        "macOS": {
            "frameworks": [str(sparkle / "Sparkle.framework")],
            "infoPlist": str(out_plist),
        },
    },
}))
PY

HARNESSLY_RUNTIME_BUNDLE="$bins" "$src/scripts/prepare-agent-bundle.sh" "$scratch" "$scratch/nightly.json"

build_app() (
  cd "$src"
  TAURI_CEF_HELPER_USE_APP_BINARY=1 cargo tauri build --bundles app --config "$scratch/bundle.json" "$@" -- --locked
)
name=$(jq -er .productName "$src/tauri.conf.json")
app="$src/target/release/bundle/macos/$name.app"
if [ "$identity" = - ]; then
  build_app --features smoke
  installed="$scratch/installed/$name.app"
  mkdir "$scratch/installed"
  ditto "$app" "$installed"
  codesign --verify --deep --strict --verbose=2 "$installed"
  python3 "$src/tests/run-smoke.py" "$installed"
  if [ "${HARNESSLY_TEST_SPARKLE:-}" = true ]; then
    "$src/tests/macos-test-ca.sh" install "$scratch/test-ca"
    python3 "$src/tests/sparkle-updates.py" "$installed" "$sparkle_dir" "$scratch/test-ca" "$out/sparkle-proof"
  fi
fi

build_app
codesign --verify --deep --strict --verbose=2 "$app"
test -x "$app/Contents/MacOS/Harnessly Agent"
test -d "$app/Contents/Frameworks/Sparkle.framework"
if [ "$identity" != - ]; then
  xcrun stapler validate "$app"
fi
zip="$out/Harnessly-nightly-$version-arm64.zip"
ditto -c -k --keepParent "$app" "$zip"
mkdir "$scratch/image"
ditto "$app" "$scratch/image/Harnessly.app"
ln -s /Applications "$scratch/image/Applications"
dmg="$out/Harnessly-nightly-$version-arm64.dmg"
hdiutil create -quiet -volname Harnessly -srcfolder "$scratch/image" -format UDZO -o "$dmg"
if [ "$identity" = - ]; then
  codesign --sign - --timestamp=none "$dmg"
else
  codesign --sign "$identity" --timestamp "$dmg"
fi
codesign --verify --verbose=2 "$dmg"
printf 'publish=%s\n' "$publish" >> "${GITHUB_OUTPUT:-/dev/null}"
