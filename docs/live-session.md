# The live session: a goal done on the person's computer

A chat's agent hands a goal to `computer_task`; a warm model session of the chat's runtime does it on the person's
computer and wakes the agent with the outcome. The pieces and who speaks to whom:

```
chat's agent ──computer_task──▶ runtime (internal/livesession) ──computer_*──▶ hub ──device.mcp──▶ Harnessly Desktop
                                 warm claude / codex                                     computer.cjs ▶ executor ▶ Cua Driver
```

- **The chat's agent** sees `computer_task`, `computer_task_status`, `computer_task_reply` and `computer_stop`, and no
  step-by-step tool. A refusal (no device, control is off) says how the person turns control on.
- **The live session** alone sees `computer_snapshot`, `computer_act`, `computer_act_status`, `computer_cancel` and
  `computer_list_apps`, with the schemas the desktop declares (`live_tools.json`; `TestE2EContract` compares them), and
  `task_note`, `task_ask`, `task_finish`.
- **An approval** is waited out by the runtime: it repeats the same call with `approval_id` (the hub moves it into
  `_meta`) until the person decides in the desktop's dialog, 45 s in one call. The model never handles the id.
- **What the model reads** is text and the picture (`device.go`): the CLIs show `structuredContent` instead of the content
  and would lose the picture. A batch answers with the whole window after it, so a step is one call, not two.
- **Warm**: the page asks for it as the person writes to a chat whose computer is linked and may be controlled
  (`live-session-ahead.ts`); it is kept for ten minutes.
- **The hub** counts the `computer_*` calls apart from the other device tools: 480 a minute for a machine.

## The end-to-end test

The desktop control panel starts the existing assistant and can link a single open chat to the local device.
Only the desktop can authorize that link. Changing accounts or chats drops it. The panel sends a short reply and
the current provider state through the existing desktop bridge. The provider keeps its credentials on the machine.
Only the primary page may listen for the local wake phrase. A separate window never starts a second listener.

On a canvas, pass `lanes: ["frame"]` for just the picture. The private-field check still reads
accessibility metadata on the device. The person may need to allow one frame if no tree exists.
Use the default snapshot for element refs or to check a label. `move` takes a point in the picture,
`drag` takes `point` and `to` in the same picture. `focus_window` must be a separate foreground action.
The desktop asks for consent to drag or raise a window. Older executors may refuse the new operations.
An uncertain result must never cause a second dispatch.

The real manager and a warm model (Claude by default, or set `LIVE_E2E_CODEX` to a Codex binary),
the desktop's own channel, contract, executor and Cua Driver, an X11 app; only
the hub is left out. The outcome is judged by the file on disk.

```bash
node tools/fetch-cua.mjs                                   # in a checkout of harnessly-desktop
LIVE_E2E_DESKTOP=../harnessly-desktop LIVE_E2E_RUNS=5 \
  xvfb-run -a dbus-run-session -- sh -c 'openbox --sm-disable & sleep 1 && go test ./internal/livesession -run TestE2E -v -timeout 20m'
```

`TestE2ESave` types and saves, `TestE2EStop` stops in the middle, `TestE2EAsk` answers a question through
`computer_task_reply`. Use a private display, Mousepad, GTK 3 and AT-SPI with a window manager.
Each editor gets an empty home and an independent file. The legacy fixture selected with
`LIVE_E2E_EDITOR=xedit` lacks accessible fields and cannot approve a private image.

## Rolling it out

Order: **the hub, then the machines' runtimes, then Harnessly Desktop**. Each step works with what came before it.

| Step | Why here | What people see until the next step |
| --- | --- | --- |
| 1. Hub | It holds the allowlist of device tools and the `input` right, and moves `approval_id` into `_meta`. There is no migration of the database. | A Desktop or a Mac agent from before this keeps the browser and the files. Its own control of the computer stops: the hub no longer knows `computer_batch`, `computer_ground` or the desktop's own `computer_task`. |
| 2. Runtimes | They bring `computer_task` with the live session and take the step-by-step tools from the chat's agent. Before the desktop, or an old runtime would offer its agent the new `computer_snapshot` with the old arguments. | `computer_task` answers that the person must turn control on, or that the app on that computer is too old, and names what to do. |
| 3. Harnessly Desktop | It brings the executor. Control is off until the person turns on «Управление компьютером» and grants the system's rights. | Nothing changes for a person who does not turn it on. |

One machine and one computer go first: hub, one runtime, one Mac, the checks by hand of harnessly-desktop's
`docs/cua-executor.md`; then the rest.

**An older Desktop** with a new hub and runtime: the browser and the files work; the computer is not controlled, and the
agent says to update Harnessly Desktop. The warm request of the page is not sent: the desktop does not report
`computer: true`.

**Back out**, from the quickest:

1. One person: «Управление компьютером» off in the tray. The tools leave the hub at once and both driver processes quit.
2. The desktop: install the previous build. The browser and the files go on.
3. The runtime: the previous binary. The open computer tasks end as `stopped (crashed)`, nothing of them is
   repeated. Do this only after step 1 or 2, or its agent sees the new tools under old arguments.
4. The hub last: the previous image. It ignores the stored `input` right and stops passing `computer_act`.

The old way of controlling a computer comes back only with all three on their previous versions.
