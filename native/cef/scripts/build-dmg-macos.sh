#!/usr/bin/env bash
# Build the Finder installer view and verify it after signing the disk image.
set -euo pipefail

scripts=$(cd "$(dirname "$0")" && pwd)
app=$(cd "$1" && pwd)
dmg=$(cd "$(dirname "$2")" && pwd)/$(basename "$2")
identity=${APPLE_SIGNING_IDENTITY:--}
scratch=$(mktemp -d)
mount="$scratch/mount"
mounted=

cleanup() {
  if [ -n "$mounted" ]; then hdiutil detach "$mount" -quiet || hdiutil detach "$mount" -quiet -force; fi
  rm -rf "$scratch"
}
trap cleanup EXIT

python3 -m venv "$scratch/python"
python="$scratch/python/bin/python"
"$python" -m pip --disable-pip-version-check install --only-binary=:all: --require-hashes -r "$scripts/dmg-requirements.txt"
xcrun swift "$scripts/dmg-background.swift" "$scratch"
"$scratch/python/bin/dmgbuild" -s "$scripts/dmg-settings.py" \
  -D "app=$app" -D "background=$scratch/background.png" Harnessly "$dmg"
if [ "$identity" = - ]; then
  codesign --sign - --timestamp=none "$dmg"
else
  codesign --sign "$identity" --timestamp "$dmg"
fi
codesign --verify --verbose=2 "$dmg"

mkdir "$mount"
hdiutil attach -quiet -readonly -nobrowse -mountpoint "$mount" "$dmg"
mounted=1
codesign --verify --deep --strict --verbose=2 "$mount/Harnessly.app"
"$python" - "$mount" <<'PYTHON'
from ds_store import DSStore
from pathlib import Path
import plistlib
import sys

mount = Path(sys.argv[1])
assert (mount / "Программы").readlink() == Path("/Applications")
with (mount / "Harnessly.app" / "Contents" / "Info.plist").open("rb") as f:
    info = plistlib.load(f)
assert any("harnessly" in t.get("CFBundleURLSchemes", []) for t in info.get("CFBundleURLTypes", []))
name = Path(info["CFBundleIconFile"])
if not name.suffix:
    name = name.with_suffix(".icns")
icon = mount / "Harnessly.app" / "Contents" / "Resources" / name
assert (mount / ".VolumeIcon.icns").read_bytes() == icon.read_bytes()
assert (mount / ".background.tiff").stat().st_size > 0
with DSStore.open(str(mount / ".DS_Store"), "r") as store:
    assert store["Harnessly.app"]["Iloc"] == (158, 192)
    assert store["Программы"]["Iloc"] == (482, 192)
    assert store["."]["icvp"]["iconSize"] == 128
    window = store["."]["bwsp"]
    assert not any(window.get(k) for k in ("ShowToolbar", "ShowSidebar", "ShowStatusBar"))
print("Mounted DMG: verified Finder positions, icon size, background and volume icon")
PYTHON
if [ -n "${HARNESSLY_DMG_SCREENSHOT:-}" ]; then
  open "$mount"
  id=$(xcrun swift "$scripts/dmg-finder-window.swift")
  screencapture -x -l "$id" "$HARNESSLY_DMG_SCREENSHOT"
  test -s "$HARNESSLY_DMG_SCREENSHOT"
fi
