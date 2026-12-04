#!/usr/bin/env bash
set -euo pipefail

if ! swift -e 'import Metal; import Darwin; exit(MTLCreateSystemDefaultDevice() == nil ? 1 : 0)'; then
  echo 'SKIP Holo2 inference: no Metal device on the macOS runner'
  exit 0
fi
echo 'Metal device is available'
dir=$(mktemp -d "$RUNNER_TEMP/holo2-smoke.XXXXXX")
pid=
probe_pid=
cleanup() {
  if [ -n "$probe_pid" ]; then
    kill "$probe_pid" 2>/dev/null || true
    wait "$probe_pid" 2>/dev/null || true
  fi
  if [ -n "$pid" ]; then
    kill "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
  fi
  rm -rf "$dir"
}
trap cleanup EXIT
python3 -m venv "$dir/venv"
"$dir/venv/bin/pip" -q install 'uv==0.13.12'
"$dir/venv/bin/uv" -q pip install --python "$dir/venv/bin/python" 'mlx-vlm==0.8.0' 'mlx==0.32.4' 'mlx-audio==0.6.2'
export HARNESSLY_GROUNDING_LOCAL_URL=http://127.0.0.1:8765/v1
APC_ENABLED=1 "$dir/venv/bin/mlx_vlm.server" --host 127.0.0.1 --port 8765 --max-pixels 2000000 > "$dir/server.log" 2>&1 &
pid=$!
ready=0
for _ in $(seq 1 90); do
  if curl -fsS "$HARNESSLY_GROUNDING_LOCAL_URL/models" -o /dev/null 2>/dev/null; then ready=1; break; fi
  if ! kill -0 "$pid" 2>/dev/null; then tail -30 "$dir/server.log"; exit 1; fi
  sleep 1
done
if [ "$ready" != 1 ]; then tail -30 "$dir/server.log"; exit 1; fi
if ! curl -fsS --max-time 480 "$HARNESSLY_GROUNDING_LOCAL_URL/chat/completions" -H 'Content-Type: application/json' \
        --data '{"model":"mlx-community/Holo2-4B-4bit","messages":[{"role":"user","content":"Reply OK"}],"max_tokens":12,"enable_thinking":false}' \
        -o "$dir/warmup.json"; then
  tail -30 "$dir/server.log"
  exit 1
fi
echo 'Holo2 model loaded and generated a warm-up response'
"$dir/venv/bin/python" - "$dir/vision-warmup.json" <<'PYIMAGE'
import base64
import io
import json
import sys
from PIL import Image, ImageDraw, ImageFont

canvas = Image.new("RGB", (640, 360), "#f8f9fa")
draw = ImageDraw.Draw(canvas)
draw.rounded_rectangle((145, 100, 260, 138), radius=12, fill="#3441a7")
draw.text((151, 110), "Pointer sample", fill="white", font=ImageFont.load_default(size=15))
encoded = io.BytesIO()
canvas.save(encoded, format="JPEG")
contents = [
    {"type": "image_url", "image_url": {"url": "data:image/jpeg;base64," + base64.b64encode(encoded.getvalue()).decode()}},
    {"type": "text", "text": "Locate the button labelled Pointer sample. Return only a JSON object with integer x and y coordinates on a scale of 0 to 1000."},
]
with open(sys.argv[1], "w") as out:
    json.dump({"model": "mlx-community/Holo2-4B-4bit", "messages": [{"role": "user", "content": contents}], "temperature": 0, "max_tokens": 64, "enable_thinking": False}, out)
PYIMAGE
if ! curl -fsS --max-time 120 "$HARNESSLY_GROUNDING_LOCAL_URL/chat/completions" -H 'Content-Type: application/json' \
        --data-binary "@$dir/vision-warmup.json" --write-out 'Vision warmup: %{time_total} s\n' -o "$dir/vision-out.json"; then
  tail -80 "$dir/server.log"
  exit 1
fi
jq -r '.choices[0].message.content // "no model content"' "$dir/vision-out.json" | cut -c1-160
"$dir/venv/bin/python" tools/desktop-computer-bench/model-probe.py "$RUNNER_TEMP/grounding-proof" > "$dir/probe.log" 2>&1 &
probe_pid=$!
sleep 1
export HARNESSLY_GROUNDING_LOCAL_URL=http://127.0.0.1:8766/v1
export HARNESSLY_GROUNDING_FIXTURE_APP="$dir/Grounding Fixture.app"
mkdir -p "$HARNESSLY_GROUNDING_FIXTURE_APP/Contents/MacOS"
cat > "$HARNESSLY_GROUNDING_FIXTURE_APP/Contents/Info.plist" <<'PLIST'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>CFBundleIdentifier</key><string>com.example.GroundingFixture</string>
  <key>CFBundleExecutable</key><string>GroundingFixture</string>
  <key>CFBundleName</key><string>Grounding Fixture</string>
  <key>CFBundlePackageType</key><string>APPL</string>
  <key>CFBundleVersion</key><string>1</string>
</dict></plist>
PLIST
swiftc -parse-as-library tools/desktop-computer-bench/ModelWindow.swift -o "$HARNESSLY_GROUNDING_FIXTURE_APP/Contents/MacOS/GroundingFixture"
codesign --force --sign - "$HARNESSLY_GROUNDING_FIXTURE_APP"
if ! bash tools/desktop-computer-bench/run-fixture.sh "$1" --case model_ground; then
  tail -60 "$dir/probe.log"
  tail -80 "$dir/server.log"
  exit 1
fi
