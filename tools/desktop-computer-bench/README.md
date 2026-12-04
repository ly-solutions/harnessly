# macOS computer use benchmark

This benchmark runs 15 deterministic checks against Harnessly Agent's stdio MCP interface. It opens built-in apps and uses disposable TextEdit, Finder, and Safari fixtures. Each test checks the resulting AX state, decoded image dimensions or bytes, or a specific refusal. The two-app test checks that Safari keeps the foreground while a second MCP session changes TextEdit.

Run on a test account with Screen Recording and Accessibility granted to Harnessly Agent and a workspace with Computer use enabled. Finish first-run welcome screens in TextEdit, Finder, Safari, Calculator, and Notes. The benchmark opens System Settings to verify its protection. Choose individual cases with repeated `--case` options.

```sh
python3 tools/desktop-computer-bench/bench.py --list
python3 tools/desktop-computer-bench/bench.py --out computer-bench.json -- \
  "/Applications/Harnessly.app/Contents/MacOS/Harnessly Agent" --mcp WORKSPACE_UUID
```

The report contains pass/fail, elapsed milliseconds, and short failure reasons. It omits AX trees and screenshots. The separate `native-agent` CI workflow tests leases and foreground scheduling and checks Retina cropping and cursor exclusion when the runner has Screen Recording or reports the capture tests as skipped.
