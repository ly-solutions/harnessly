"""Verify the permissions in the signed app and every CEF helper."""
import plistlib
import subprocess
import sys
from pathlib import Path


app = Path(sys.argv[1])
helpers = sorted((app / "Contents" / "Frameworks").glob("*Helper*.app"))
if not helpers:
    raise SystemExit("The signed app has no CEF helpers")
for bundle in (app, *helpers):
    with (bundle / "Contents" / "Info.plist").open("rb") as stream:
        info = plistlib.load(stream)
    for key in ("NSMicrophoneUsageDescription", "NSCameraUsageDescription"):
        if not info.get(key):
            raise SystemExit(f"{bundle.name}: missing {key}")
    output = subprocess.check_output(["codesign", "--display", "--entitlements", ":-", str(bundle)])
    if not plistlib.loads(output).get("com.apple.security.device.audio-input"):
        raise SystemExit(f"{bundle.name}: audio-input missing from the signature")
print(f"Verified the signed microphone entitlement and usage descriptions in the app and {len(helpers)} CEF helpers")
