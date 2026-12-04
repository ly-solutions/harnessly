#!/usr/bin/env bash
# Stage the Agent as a bundle input so Tauri signs the complete app once.
set -euo pipefail

repo=$(cd "$(dirname "$0")/../../.." && pwd)
scratch=$1
base_config=${2:-}
mkdir -p "$scratch"
scratch=$(cd "$scratch" && pwd)
staging="$scratch/Agent.app"
src="$repo/native/cef"
export APPLE_SIGNING_IDENTITY=${APPLE_SIGNING_IDENTITY:--}
RUSTUP_TOOLCHAIN=1.96.0 "$repo/native/agent/build-macos.sh" "$staging"
"$src/scripts/stage-sparkle.sh" "$scratch/sparkle"

python3 - "$scratch" "$staging/Contents" "$base_config" "$src" <<'PYTHON'
import json
import os
import plistlib
import sys
from pathlib import Path

scratch, contents = (Path(arg) for arg in sys.argv[1:3])
base_config = sys.argv[3]
config = json.loads(Path(base_config).read_text()) if base_config else {}
macos = config.setdefault("bundle", {}).setdefault("macOS", {})
macos["signingIdentity"] = os.environ["APPLE_SIGNING_IDENTITY"]
macos.setdefault("frameworks", []).append(str(scratch / "sparkle" / "Sparkle.framework"))
if "infoPlist" not in macos:
    # Test and engineering bundles use a separate feed when their test needs one.
    with (Path(sys.argv[4]) / "Info.plist").open("rb") as f:
        info = plistlib.load(f)
    for key in ("SUFeedURL", "SUPublicEDKey", "SURequireSignedFeed", "SUVerifyUpdateBeforeExtraction"):
        info.pop(key, None)
    test_info = scratch / "TestInfo.plist"
    with test_info.open("wb") as f:
        plistlib.dump(info, f)
    macos["infoPlist"] = str(test_info)
files = macos.setdefault("files", {})
for source in contents.rglob("*"):
    if source.is_file():
        files[str(source.relative_to(contents))] = str(source)
(scratch / "bundle.json").write_text(json.dumps(config))
PYTHON
