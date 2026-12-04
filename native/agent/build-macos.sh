#!/usr/bin/env bash
# Install the helper before signing the enclosing Harnessly app.
set -euo pipefail

src=$(cd "$(dirname "$0")" && pwd)
app=$1
case "$(uname -m)" in
  arm64) target=aarch64-apple-darwin ;;
  x86_64) target=x86_64-apple-darwin ;;
  *) exit 2 ;;
esac
export MACOSX_DEPLOYMENT_TARGET=14.0
export CARGO_TARGET_DIR="${CARGO_TARGET_DIR:-$src/target}"
cargo build --locked --release --target "$target" --manifest-path "$src/Cargo.toml"
install -d "$app/Contents/MacOS" "$app/Contents/Library/LaunchAgents" "$app/Contents/Resources/AgentNotch"
install -m 644 "$src/notch/LICENSE-DynamicNotchKit" "$app/Contents/Resources/"
install -m 644 "$src"/notch/Sources/AgentNotch/Resources/* "$app/Contents/Resources/AgentNotch/"
install -m 644 "$src/ru.harnessly.desktop.agent.plist" "$app/Contents/Library/LaunchAgents/"
binary="$app/Contents/MacOS/Harnessly Agent"
swiftc -target "$(uname -m)-apple-macosx14.0" -swift-version 5 -parse-as-library -O -import-objc-header "$src/Agent-Bridging-Header.h" \
  "$src/../bridge/AgentXPCSigning.swift" "$src/Agent.swift" "$src/AgentMenu.swift" "$src/ComputerUse.swift" "$src/ScreenShield.swift" "$src/DesktopNotifications.swift" \
  "$src/FolderBookmarks.swift" "$src/ComputerApproval.swift" "$src/ComputerCapture.swift" "$src/ComputerCursor.swift" "$src/ComputerGrounder.swift" "$src/ComputerScheduler.swift" \
  "$src/ComputerAccessibility.swift" "$src/ComputerSkyLight.swift" \
  "$src/AgentNotchBridge.swift" "$src"/notch/Sources/AgentNotch/*.swift \
  "$CARGO_TARGET_DIR/$target/release/libharnessly_agent.a" \
  -framework AppKit -framework SwiftUI -framework Security -framework CoreGraphics -framework SystemConfiguration \
  -framework ApplicationServices -framework Carbon -framework IOKit -framework ScreenCaptureKit -framework UserNotifications \
  -o "$binary"
codesign --force --options runtime --identifier ru.harnessly.desktop.agent \
  --sign "${APPLE_SIGNING_IDENTITY:--}" "$binary"
if [ -n "${HARNESSLY_RUNTIME_BUNDLE:-}" ]; then
  for component in harnessly-runtime harnessly-machine harnessly; do
    install -m 755 "$HARNESSLY_RUNTIME_BUNDLE/$component" "$app/Contents/MacOS/$component"
    codesign --force --options runtime --identifier "ru.harnessly.desktop.$component" \
      --sign "${APPLE_SIGNING_IDENTITY:--}" "$app/Contents/MacOS/$component"
  done
fi
