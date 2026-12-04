# Computer use on macOS

Computer use requires a running Harnessly Agent, an unlocked macOS session, the workspace's Computer use grant, and macOS Screen Recording and Accessibility. The device channel and the local MCP client expose the same tool definitions.

Start with `computer_snapshot` and an application bundle ID. The default `som` view returns an Accessibility tree and a marked screenshot. Use the returned `target` to keep selecting the same window, and the snapshot ID for `computer_click`, `computer_type`, and `computer_zoom`. Screenshot dimensions are in image pixels. Input and zoom use logical points relative to the window. Take a new snapshot after a write. An `unverifiable` effect means the OS could not establish the result of dispatch, so inspect the target before deciding whether another action is needed.

Input reserves the target window for 20 seconds. An agent can renew the lease with `computer_acquire` and release all its windows on that Mac with `computer_release`. Other agents can still observe the window. Foreground input asks for consent on the Mac and waits for exclusive foreground control. Press ⌘⇧Esc on the Mac to stop computer use.

`computer_shortcuts` discovers and invokes workflows explicitly configured by the Mac's operator in `HARNESSLY_COMPUTER_SHORTCUTS`, one Shortcut name per line. Each invocation needs local confirmation. `computer_batch` can run up to eight Accessibility steps in one target window. Provide the exact label for each step and the expected label or value after the step. The runner refreshes the tree between actions and stops at the first outcome it cannot verify. A recorded workflow can reuse this format and choose one plan from several candidates before dispatch.

The operator can restrict access to a comma-separated set of bundle IDs in `HARNESSLY_COMPUTER_ALLOWED_APPS`. System authorization prompts, terminal apps, password managers, and Harnessly windows are protected. The supported background event route uses Core Graphics. An experimental SkyLight pointer route can be enabled in the Agent process environment with `HARNESSLY_COMPUTER_SKYLIGHT=1`. Its private API may change on macOS updates. See [Cua's SkyLight ABI notes](https://raw.githubusercontent.com/trycua/cua/main/libs/cua-driver/rust/crates/platform-macos/src/input/skylight.rs).

## Optional UI grounding

`computer_ground` searches Accessibility labels first. If one exact match is actionable, the tool returns its index. A configured model can locate a visible control on a window with sparse Accessibility data. The local model evaluates a full frame and a Retina crop around its first candidate, each resized to at most 230,400 pixels. The tool returns a proposed point in window coordinates that the caller can verify before clicking.

The local provider uses [Holo2-4B in 4-bit MLX](https://huggingface.co/mlx-community/Holo2-4B-4bit) ([original model, Apache 2.0](https://huggingface.co/Hcompany/Holo2-4B)). Start a loopback [MLX-VLM server](https://github.com/Neywa-Labs/mlx-vlm#server-fastapi) on Apple Silicon. The server loads the checkpoint on the first request when started without `--model`. Supply `HARNESSLY_GROUNDING_LOCAL_URL=http://127.0.0.1:8765/v1` in the Agent process environment.

```sh
uvx --from 'mlx-vlm==0.8.0' --with 'mlx==0.32.4' --with 'mlx-audio==0.6.2' \
  mlx_vlm.server --host 127.0.0.1 --port 8765 --max-pixels 2000000
```

An operator can explicitly enable a remote fallback with `HARNESSLY_GROUNDING_REMOTE_URL` pointing to an HTTPS vLLM-compatible endpoint serving [Holo-3.1-35B-A3B](https://huggingface.co/Hcompany/Holo-3.1-35B-A3B). Remote grounding sends the current app window image to that server only when the local provider cannot find a reliable candidate. Set provider authentication, if required, through `HARNESSLY_GROUNDING_LOCAL_KEY` or `HARNESSLY_GROUNDING_REMOTE_KEY` in the Agent process environment. With no available provider, use `computer_zoom` to inspect the target directly.
