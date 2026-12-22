# Your agent memory on all your machines

Claude Code keeps what it learns about a project in memory notes:
`<CLAUDE_CONFIG_DIR or ~/.claude>/projects/<entry>/memory/*.md`. Each machine keeps its own copy. With memory sync on,
a note written on one of your machines reaches your other machines through the hub. It reaches only machines that belong
to you, never anyone else's.

It is off by default. On a machine registered by this version the hub's `HUB_MEMORY_SYNC=on` is enough. A machine
registered before needs its own line too, or `machines.memory` with `applyTo: all` in the
[installation document](installation.md):

| Where | Setting |
| --- | --- |
| hub | `HUB_MEMORY_SYNC=on` serves `POST /agent/memory/pull`, `/agent/memory/put` and `/agent/memory/projects` (otherwise 404) |
| runtime | `RUNTIME_MEMORY_SYNC_URL=http://127.0.0.1:<agent port>/memory`, the memory relay of the machine's agent |
| agent with an observe link | `AGENT_HUB_MEMORY=on` (a machine linked by its own cluster takes no part without it) |

The agent's kill switch turns it off with everything else the hub reaches. Once both sides have it, the person switches it
for a machine: Settings → Machines, «Claude's memory», or `harnessly settings set sync.memory off`. Off, nothing syncs by
itself; `harnessly memory sync` still does.

## What syncs

- **Only memory notes.** These are the `*.md` files of a project's `memory/` folder: letters, digits, `.`, `-` and `_`,
  no leading dot, at most 256 KiB each. Nothing else of the project or of Claude Code's settings syncs, and neither do
  transcripts.
- **Project identity.** A project is identified by its git remote (`origin`, else the first remote), normalized:
  `git@example.com:acme/app.git` and `https://example.com/acme/app` are both `git:example.com/acme/app`. The project's
  folder can differ from machine to machine.
  A folder without a remote does not sync, unless its person asks for it in one of two ways. A file
  `.harnessly-memory-project` in the folder, whose first line is a key (letters, digits, `.`, `_`, `-`, at most 64), names
  the project `dir:<key>`: folders of different machines with the same key are one project, and the key wins over a
  remote. With `RUNTIME_MEMORY_LOCAL_FOLDERS=on` on the runtime, a folder with neither is the project `dir:<its absolute
  path>`: machines that keep the folder at the same path share it (a path with a space in it does not sync).
- **Owner.** A note belongs to the person who owns the machine that sends it (the machine's `created_by`), and only
  while that person still has a role in the machine's space. The request is signed with the machine's key under its own
  domain (`harnessly-agent-memory-v1`) and cannot choose a person: it may say whose memory it means (`for`, the tag of
  the safe's `who`), and the hub answers 409 `person_changed` when the machine is somebody else's by now. Two people with machines
  in the same space have separate memories. A revoked machine, a disabled one, or one whose person left the space gets
  403. Its former owner's memory is out of its reach.
- **A machine that changed hands.** Where the hub has a [safe](store.md), the runtime also asks it whose the machine is
  and remembers the answer. When the owner changes, the notes that are on the machine are the previous owner's: they are
  neither sent nor changed until the new owner runs `harnessly memory sync` in the project's folder. Two kinds of folders
  need no such word: one synced before the machine kept whose notes it has, when the new owner's memory in the hub has
  those notes, and one of a machine that came back to its first owner, when nobody changed it meanwhile. A hub without a safe,
  or an older one, cannot say it, and then the notes of a handed-over machine go into the new owner's memory at the first
  sync, as before: clear them, or switch the sync off, before you hand such a machine over.
- **Sign-ins.** A note with the token of a Claude subscription in it is not sent; the report says so.
- **Limits.** At most 1000 notes per project, 200 projects per pull, and 240 requests a minute per machine.

## When it syncs

- When the runtime starts (tried again from 5 seconds on until the hub answers), every ten minutes, and soon after a
  project is added to harnessly. The runtime asks the hub which projects it has notes of and takes the ones whose folder
  is on this machine: the projects synced before, harnessly's own projects and, with `RUNTIME_MEMORY_LOCAL_FOLDERS=on`,
  the ones named by a path that exists here. So a new machine has the notes before the first Claude conversation. A
  project whose notes did not change on either side is not asked for, and no empty memory folder is made. A project
  without a folder here waits: `harnessly memory` and Settings → Machines name it, and it comes once its folder does.
- About half a minute after a turn of Claude ends, or its chat does, if the notes of that folder changed.
- Before a Claude conversation starts, the runtime syncs that conversation's project, for 5 s at most. A slow or
  unreachable hub never stops the start: the conversation starts with the notes the machine has. A sync replaces a
  file in one rename, so a session never reads half a note.
- `harnessly memory sync` syncs the project of the current folder (`--cwd DIR` for another one, `--all` for every
  project synced before). Run it again after a failure; that is always safe. `harnessly memory` shows what is true now
  (waiting for the hub, a hub that keeps no memory, in step), the projects that wait, the conflicts nobody merged, and the
  last sync that did something: what was pulled, pushed and deleted, and the errors. The report is kept in
  `<data dir>/v2/memory-sync.json`. The same command works as a launcher hook (for example a Claude Code `SessionStart`
  hook running `harnessly memory sync`).

If Claude Code's `settings.json` sets `autoMemoryDirectory`, one folder holds the notes of all projects and nobody can say
which note is whose. Nothing syncs by itself then, and the state says why.

A hub or a machine agent of before does not name the projects. The runtime then pulls the projects of this machine one
by one, at the start and every 30 minutes, and cannot say what waits.

## How a sync decides

Each memory folder keeps `.harnessly-sync.json`: the project id and, for each note, the version it last saw (a hash of
the text). The hub writes a note only when it is still at the version the writer saw. Otherwise it answers with the
newer note and keeps it.

| Here | In the hub | What happens |
| --- | --- | --- |
| unchanged | changed | pulled |
| changed | unchanged | pushed |
| new | none | pushed |
| none, never seen here | present | pulled |
| deleted here since the last sync | unchanged | deleted in the hub (a tombstone, so the other machines learn of it) |
| unchanged | deleted | moved to `.harnessly-sync-trash/` |
| changed | deleted | pushed again (the edit wins) |
| changed | changed | **conflict** |

On a conflict the local note stays as it is. The other version is written beside it as
`<name>.conflict-<version>.md`, and the report names the machine it came from. Merge them into the note and delete the
copy; the next sync pushes the merged note. While the copy is there the note is neither sent nor replaced, and every
report names it: a note nobody merged never goes over the other machine's. If the note went on elsewhere meanwhile, the
sync after the merge makes a new conflict with the newer version. When both sides have become the same, nothing is held.
Conflict copies never sync. A machine without the notes deletes nothing in the hub, and a note that is there but cannot
sync (over 256 KiB, unreadable, not a regular file) is not a deleted one: it stays as it is on both sides. Any failure (the hub offline, a refusal, a full
disk) is reported, and the local notes it touched stay as they were.

## Another way to the hub

The runtime talks to the memory through these calls, so another service can take the agent's place:
`POST <url>/pull {projects}` → `{notes}` and `POST <url>/put {project, name, body | delete, base}` → `{note}` or
`{conflict}`. `POST <url>/projects {}` → `{projects: [{id, notes, updatedAt}]}` is optional (404 or 501: the service does
not have it): the person's projects, the one changed last first, at most 1000, with the count of the notes that are there
and the time of the last change, a removal included (types in `internal/hubproto/memory.go`, client in `internal/memsync`). The runtime signs each request with
its secret under the audience `harnessly-memory-relay`.
