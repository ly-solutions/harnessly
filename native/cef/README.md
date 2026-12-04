# Harnessly for Mac

This macOS arm64 target loads an HTTPS hub in CEF. It uses Rust 1.95.0,
Tauri 3.0.0-alpha.6, the matching CLI and a maintained copy of
tauri-runtime-cef 3.0.0-alpha.7. Cargo.lock pins the CEF distribution
through cef and cef-dll-sys at 154.5.0+154.0.34.

The fork starts at upstream commit `81bfb7ca8f1a17be1e48c9b0d167c77b2137f9d3`.
It makes both Tauri IPC transports opt in by webview, native main frame and
exact origin. The panel and popups have no IPC capability. On macOS, the stock bundler
builds an independent helper with its own renderer hook. The patch in
`vendor/` lets the bundler use the application binary for the helper
bundles before signing them. Its `cef_entry_point` runs the renderer from
the same runtime fork and keeps the transport policy in one place. Hub-controlled
content that must not have top-frame access needs an opaque sandbox or a
different origin, as required by the browser's same-origin model.

From this directory on Apple Silicon with macOS 14 or newer:

```sh
vendor/install-tauri-cli.sh
bundle=$(mktemp -d)
scripts/prepare-agent-bundle.sh "$bundle"
TAURI_CEF_HELPER_USE_APP_BINARY=1 cargo tauri build --bundles app \
  --config "$bundle/bundle.json" -- --locked
open target/release/bundle/macos/Harnessly.app --args --hub https://hub.example.com
```

The Agent build also needs Rust 1.96.0. Use the Nightly workflow to include
the runtime executables and Sparkle. See [the installation guide](INSTALL.md)
for the packaged build.

The CI build enables the `smoke` feature and verifies the ad hoc signature and
nested CEF code before launching the app. Its HTTP fixture checks the bridge
handshake, iframe and profile isolation, browser panel, CDP, OOPIF, popup and
native takeover. The smoke artifact is for CI use.

## Nightly distribution

`native-cef-nightly.yml` builds an Apple Silicon app and disk image every
night. It embeds Sparkle 2.10.1 and the Agent before signing the app.
The run verifies the installed app and the Finder layout of the signed DMG.
Download [Harnessly for Apple Silicon](https://github.com/ly-solutions/harnessly/releases/download/desktop-cef-nightly/Harnessly-macOS-arm64.dmg).

By default the app is signed ad hoc. Set all of the repository secrets
`APPLE_CERTIFICATE`, `APPLE_CERTIFICATE_PASSWORD`, `APPLE_SIGNING_IDENTITY`,
`APPLE_ID`, `APPLE_PASSWORD` and `APPLE_TEAM_ID` to enable Developer ID
signing and app notarization with the same bundle identifier.

The app pins the public EdDSA key and the signed appcast URL in `Info.plist`.
The matching `SPARKLE_PRIVATE_KEY` repository secret is used only by the
appcast signing step. The nightly on `main` publishes that appcast after
uploading the full update archive to `desktop-cef-updates` and placing deltas
for up to two previous versions beside the appcast in `desktop-cef-nightly`.
Sparkle falls back to the full archive as needed. Keep the same update key
across builds on this channel.

### Target hub release checks

- On every target hub, an installation administrator checks
  `GET /api/admin/switches?prefix=hub-devices` and verifies that the effective
  `hub-devices` switch is enabled for the rollout cohort. A more specific disabled
  row overrides an enabled installation-wide row. Use the
  [rollout switch API](../../docs/hub/rollout-switches.md) to manage the rollout.
- With a signed-in test account in that cohort, confirm `GET /api/me/devices`
  returns HTTP 200 without recording device data, then pair the Mac and confirm
  the Agent comes online. The HTTPS CI fixture enables its own switch and cannot
  verify the target hub's settings.

## Upgrading CEF

1. Check the macOS arm64 CEF distribution and Chromium milestone in
   [the CEF build index](https://cef-builds.spotifycdn.com/index.json).
   Pick a corresponding cef-rs release and review its ABI changes.
2. Update the exact `cef` and `cef-dll-sys` pins in
   `vendor/tauri-runtime-cef/Cargo.toml`, then regenerate `Cargo.lock`.
   Review the runtime, bundler and CEF dependency versions in the lockfile.
   When upgrading Tauri too, refresh the checksum-pinned CLI sources, rebase
   the bundler patch, and retain the renderer from the application's fork.
3. Run the signed Mac smoke and the real-hub journey on a CI branch. Require
   the top-frame handshake, iframe boundaries, same-origin profile isolation,
   native focus takeover, CDP and popup/OOPIF checks. Verify the Agent peer
   identity and the nested signatures again on the resulting release bundle.
4. Build a candidate with a disposable copy of a profile from the previous
   Chromium milestone. Check that the signed update leaves the correct
   workspace and sessions usable, and verify a Sparkle delta and full
   installation before updating the feed. Keep the last signed archives
   available. Test profile compatibility before publishing a build that
   rolls Chromium back.

The desktop team owns this procedure. The target for a critical Chromium
security fix is a signed desktop release within seven days.
