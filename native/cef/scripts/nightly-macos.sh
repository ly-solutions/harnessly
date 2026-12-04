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
installed_dir=
cleanup() {
  if [ -f "$scratch/test-ca/ca.pem" ]; then
    python3 - "$src/tests/macos-test-ca.sh" "$scratch/test-ca" <<'PYTHON'
import subprocess
import sys

try:
    subprocess.run([sys.argv[1], "remove", sys.argv[2]], timeout=15)
except subprocess.TimeoutExpired:
    print("The macOS trust settings did not respond during test cleanup.", file=sys.stderr)
PYTHON
  fi
  if [ -n "$keychain" ]; then security delete-keychain "$keychain"; fi
  if [ -n "$installed_dir" ]; then rm -rf "$installed_dir"; fi
  rm -rf "$scratch"
}
trap cleanup EXIT

sparkle_dir="$scratch/sparkle"

# Tauri treats a set but empty certificate as a certificate to import.
for var in APPLE_CERTIFICATE APPLE_CERTIFICATE_PASSWORD APPLE_SIGNING_IDENTITY APPLE_ID APPLE_PASSWORD APPLE_TEAM_ID; do
  [ -n "${!var:-}" ] || unset "$var"
done
publish=0
if [ "${SPARKLE_KEY_AVAILABLE:-}" = true ]; then publish=1; fi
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
jq -n --arg version "$version" '{version:$version}' > "$scratch/nightly.json"
HARNESSLY_RUNTIME_BUNDLE="$bins" "$src/scripts/prepare-agent-bundle.sh" "$scratch" "$scratch/nightly.json"
install -m 755 "$sparkle_dir/bin/generate_appcast" "$out/generate_appcast"
install -m 755 "$sparkle_dir/bin/sign_update" "$out/sign_update"

build_app() (
  local config=$1
  shift
  cd "$src"
  TAURI_CEF_HELPER_USE_APP_BINARY=1 cargo tauri build --bundles app --config "$config" "$@" -- --locked
)
name=$(jq -er .productName "$src/tauri.conf.json")
app="$src/target/release/bundle/macos/$name.app"
if [ "$identity" = - ]; then
  # Chromium's sandboxed audio utility can read the signed bundle's resources.
  python3 "$src/tests/voice_fixture.py" "$scratch/microphone.wav"
  jq --arg wav "$scratch/microphone.wav" '.bundle.macOS.files["Resources/SmokeMicrophone.wav"]=$wav' \
    "$scratch/bundle.json" > "$scratch/smoke.json"
  build_app "$scratch/smoke.json" --features smoke
  mkdir -p "$HOME/Applications"
  installed_dir=$(mktemp -d "$HOME/Applications/Harnessly-nightly.XXXXXX")
  installed="$installed_dir/$name.app"
  mv "$app" "$installed"
  codesign --verify --deep --strict --verbose=2 "$installed"
  # Publishing requires clean Quit. The synthetic audio probe runs separately.
  HARNESSLY_CEF_SKIP_VOICE_SMOKE="$publish" python3 "$src/tests/run-smoke.py" "$installed"
  if [ "${HARNESSLY_TEST_SPARKLE:-}" = true ]; then
    "$src/tests/macos-test-ca.sh" install "$scratch/test-ca"
    python3 "$src/tests/sparkle-updates.py" "$installed" "$sparkle_dir" "$scratch/test-ca" "$out/sparkle-proof"
  fi
fi

if [ "$publish" = 1 ]; then
  # Test builds never check the public feed. Pin its key before signing release.
  jq --arg plist "$src/Info.plist" '.bundle.macOS.infoPlist=$plist' "$scratch/bundle.json" > "$scratch/release.json"
  mv "$scratch/release.json" "$scratch/bundle.json"
fi
build_app "$scratch/bundle.json"
test ! -e "$app/Contents/Resources/SmokeMicrophone.wav"
codesign --verify --deep --strict --verbose=2 "$app"
python3 "$src/tests/verify-media-signing.py" "$app"
test -x "$app/Contents/MacOS/Harnessly Agent"
test -d "$app/Contents/Frameworks/Sparkle.framework"
if [ "$identity" != - ]; then
  xcrun stapler validate "$app"
fi
zip="$out/Harnessly-nightly-$version-arm64.zip"
ditto -c -k --keepParent "$app" "$zip"
dmg="$out/Harnessly-nightly-$version-arm64.dmg"
APPLE_SIGNING_IDENTITY="$identity" "$src/scripts/build-dmg-macos.sh" "$app" "$dmg"
printf 'publish=%s\n' "$publish" >> "${GITHUB_OUTPUT:-/dev/null}"
