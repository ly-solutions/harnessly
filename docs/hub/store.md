# The store

The store keeps the main copy of people's data — first the Sinopia library — in the hub, and a machine holds a working
copy of it. A file is a chain of revisions in a database; its contents are blobs addressed by their sha256. An edit on
one machine reaches the other machines of the space in seconds, a machine that was off catches up when it is back, and
a write made on a stale copy is kept beside the file instead of being lost.

There is always a store. A runtime with no hub keeps one inside its own process, SQLite and a folder in its data
folder, with the same model, so a hub connected later can take it over (`hub store migrate`).

## Collections

Every space has its own collections; a machine reaches only the ones of the space it belongs to.

| Collection | What it holds |
| --- | --- |
| `design` | the Sinopia library: projects, boards, artifacts. Hidden files do not sync, except a project's `.owner.json`, the shelves in `.folders/`, a project's published files for guests (`.media/published/<file>`: the deck's PDF, a video's MP4) and its PDF mark (`.media/pdf-auto`) |
| `uploads` | files people put into a chat, pictures and attachments |
| `files` | any other file an agent or a person keeps |
| `handoff` | what one machine passes to another |
| `resume` | one room per person (`resume-<user id>`), not per space: each machine's sealed snapshots of its chats, read only by the person's own machines, 403 to anyone else ([resume.md](resume.md)) |
| `apps` | the files of a space's apps: their storage areas under `storage/` (docs/apps.md); a machine sees only its own person's user and chat areas; the team's apps (`team/`), the guest links (`guests/<person>/`) and their packages (`bundles/`) |
| `projects`, `systems`, `videos`, `decks` | the records of a library's entities: one small JSON file `<project id>.json` per project (`projects`: a site or anything not named below), design system, video or deck, `{id, title, kind, preview, kit, machine, at}`. They follow the access of the project they name: a person's machine sees and writes only the records of projects open to them. The hub also takes each committed record into the project's row (`design_projects`: title, kind, preview, kit, working-copy machine) unless the hub has a newer edit of its own. The files of the entity stay in `design`. The runtime keeps the same records in its own store, with or without a hub (see «Who owns a design entity») |

A shelf (`.folders/<person>.json`) names a person's projects and folders, so it is not shared with the space: it
reaches the machines of that person and the machines whose access names them, by person or team. A shared machine that
does not name them keeps a shelf only while the latest revision is its own. A machine open to the whole space has its
maker's shelf and the ones it wrote.

`design` takes only the files of a library (no executables, no tool configuration). The others take any relative path.
A collection is a room of the store named `<collection>-<space id>`.

## How a machine reaches it

1. The runtime reads the hub's `GET /api/capabilities`. Without the capability `store` (an older hub) it keeps its data as before and asks again every ten minutes.
2. It asks for a session with `POST /agent/store`, signed with the machine's own Ed25519 key, the same key it dials the
   hub with (`machine.json`). Nobody hands out a token: a machine that is revoked, switched off or moved to another
   space loses the store within thirty seconds, with its session still in hand.
3. With the session (an hour; a new one is asked before it runs out, or on a 401) it speaks the store's API under
   `/store/v1/collections/<collection>/`.

| Method and path | What it does |
| --- | --- |
| `HEAD`, `GET`, `PUT blobs/<sha256>` | a blob: is it there, read it, put it (the body must hash to its name) |
| `POST blobs/missing` | `{shas: […]}` (at most 500): which of these blobs the collection does not hold, `{missing: […]}`. One request before a batch of uploads instead of a `HEAD` for each; the caller is judged as for `HEAD` |
| `POST commit` | a new revision of a path on top of the revision the writer started from (`base`); a stale base answers `409` with the current revision |
| `GET changes?since=<rev>&wait=<s>` | every path changed after a revision; with `wait`, held until something changes (a long poll) |
| `GET current?path=<p>` | the newest revision of a path |
| `GET history` | the revisions of a path |
| `GET`, `POST leases`, `POST leases/release` | who edits which board now |
| `GET health` | the store answers |

| `GET snapshot?prefix=<folder>/&at=<rev>` | a folder as it was at a revision: the newest revision of each path not newer than `at` |

A blob read by its hash is the same bytes forever: it is served with `ETag` and an immutable cache.

## Who gets which project

The `design` collection is the space's library, but a machine gets only the projects its person — the one its runtime
runs for — has a role in ([design access](design-access.md)): the files of a personal project never reach a machine of
someone with no role in it. A project the hub has no row for (made before access existed, a kit) is open to all, unless
the hub keeps such projects closed (`HUB_DESIGN_UNRECORDED=closed`).

- `changes`, `current`, `history` and `snapshot` leave out what the machine does not see; `changes` names that in
  `scope`. When the scope changes (a role given or taken), the machine reads the room again from the start: a project it
  was given arrives whole; the files of one it lost are removed when they were not edited there (an edit stays). A
  library several runtimes of one machine share (`RUNTIME_DESIGN_SHARED_DIR`) keeps them, since another runtime's
  person may still have a role.
- A write to a project the person may only view, or has no role in, is refused (`403`); the runtime does not send that
  file again until it changes, and a newer revision from the hub puts the local edit aside instead of losing it.
- A project's `.owner.json` reaching the store before the hub knows the project records it, as the runtime's `design`
  event would: the person the file names owns it when they may open the machine that sent it, otherwise the machine's
  person. Its rows then count on every machine of the space, whichever machine recorded it.
- An owner file records a project only when its folder, in any letter case, holds nothing else yet: an owner file over
  a filled folder takes nothing over. Later writes to a recorded project's `.owner.json` need its owner; a top folder that
  is not plain ASCII is not written (project ids are ASCII; a look-alike letter could pass for another project's).
- One runtime of a machine syncs a folder at a time (`<folder>/.store-sync.lock`); the others wait. A library the
  runtimes of several people share (`RUNTIME_DESIGN_SHARED_DIR`) is synced by each of them with its own person's
  projects (a lock of its own per runtime): the folder holds what any of the machine's people has a role in.

A hash is not a right. A machine that sees only some paths of a room gets contents, or names them in a
commit, only when a revision of a path it sees has them, or after it has sent those contents itself within a day. To
anyone else the store answers as if it did not hold them (`404`, listed as missing, `428` on a commit), so knowing a
hash from a log or from access since revoked neither reads a file nor copies it into another project.

What follows the same access:

- **Leases.** A lease is listed to who sees the project of its key, taken and forced off by who may edit it
  (`ask/…`, asking the holder to let go, needs only sight). Rooms other than `design` that filter paths take no leases.
- **Closed unrecorded projects** take a write only while the folder holds nothing but revisions of the person's own
  machines, or on a path whose latest revision is theirs; a record, cover or thumbnail of one is started by anyone and
  changed by its writer's person. A writer is known by the machine's name: a name two people's machines share counts as
  another's.
- **Apps.** A package (`bundles/<app>/<sum>.tgz`) is put only under its own sum and never replaced or removed. A guest
  link's area (`doc/guest-<id>.json`) is its link maker's (and its latest writer's). With closed unrecorded projects a
  document the hub has no row for is its writer's person's.
- **Kits.** A kit nobody recorded that holds another person's revisions is not claimed.
- **`uploads`, `files`, `handoff`.** The space reads them by hash as before; a path is changed or removed only by the
  person whose machine wrote it.

## Transfer

Contents travel eight at a time: a machine fetches the blobs of up to 64 revisions ahead into its tmp folder
and then applies the revisions one by one in their order; an upload sends a small group's blobs together and then commits
them one by one (an owner file has to be first, so commits are never sent at once). Text travels as gzip: a download for
a caller that asks (`Accept-Encoding: gzip`), an upload with `Content-Encoding: gzip` after the store answered
`Accept-Encoding: gzip`. A blob's sha names the bytes as they are, and an older machine or hub gets them plain.

## History, versions and pins

Under a hub the Sinopia library has no git history beside it: a board's versions, the return to one and the version a
guest link is pinned to are the `design` collection's revisions in the center, whichever machine made them and whether
the owner's machine is on (`internal/design/revisions.go`).

- A version id is the revision number as 40 hex digits (`%040x`), so the hub's and the gateway's links and `--at` take it
  like a commit; a version pinned in git before keeps opening from the old repository while it is there.
- `history?prefix=<project>/` lists a project's newest revisions; `snapshot?prefix=&at=` is the project as it was at a
  revision, which a pinned guest link is unpacked from.
- Returning to a version writes its contents over the board; the sync sends them as a new revision, so the history only
  grows. The same goes for a whole project (undo in the editor, the versions panel): what lies on the machine is pushed
  first, only the files that differ are written, and a file whose last edit the store does not have yet refuses the
  restore. The people's comments (`meta/comments/`) and the owner file belong to no version and stay as they are.
- A project's versions on the machine are runs of revisions by one person within 15 seconds of each other; a version
  saved under a name is always a line of its own.
- In the store's library an owner file without a person makes no one its owner by the Unix user (every machine may run
  as the same one): the hub's record of the project decides.
- An embedded store or no store keeps the git history as before.

## A write on a stale copy

The hub takes a write only on top of the revision the writer started from. When two machines change the same file, the
second to arrive does not overwrite the first: the hub's version takes the file's place, and the losing contents go to
`.conflicts/<path>.<machine>.<time>` in the library with a notice beside them. The runtime tells the agent that wrote
them; a small edit of a board is only kept for that agent to re-apply, a bigger one is also saved as a project of its
own, `<project>-variant-…`.

## The runtime

`RUNTIME_STORE` picks where the runtime's store is ([configuration](../configuration.md#design-library)):

| Value | What happens |
| --- | --- |
| `auto` (default) | a hub's machine syncs with its hub's store: `machine.json` in the data folder, or the observe link of an agent that also serves a cluster (`AGENT_HUB_OBSERVE_FILE`, `<data folder>/hub/machine.json`); a runtime paired with a cluster's agent and no hub leaves its data as it is; a runtime on its own keeps a store inside |
| `hub` | only the hub's store; a machine that is not a hub's syncs nothing |
| `embedded` | the store inside the process, whatever else there is |
| `off` | nothing syncs |

`RUNTIME_STORE_LIBRARY=off` keeps the store linked but leaves the Sinopia library out of it (and its history in git):
for a machine whose library another sync still keeps, such as the design-sync agent of a team's `/srv`, until that one
is retired, so two syncs of one folder never run side by side.

The store inside the runtime lives in `<data folder>/store`, SQLite next to the files' contents, unless
`RUNTIME_STORE_DB` names a Postgres (`postgres://…`) and `RUNTIME_STORE_BLOBS` a folder or S3 bucket: the same drivers
as the hub's store, for a team that runs the runtime without a hub and wants its data in its own database. what the sync knows of each folder is in
`<data folder>/store-sync`. The library folder can move (another workspace): it is synced from where it is now.

## Drivers

| | Revisions | Contents |
| --- | --- | --- |
| By default | SQLite in `HUB_STORE_DIR` (`<HUB_DATA_DIR>/store`) | the same folder |
| A hub on Postgres | the hub's database, in tables of their own (`filestore_rooms`, schemas `filestore_r_*`); through `HUB_DB_MIGRATE_URL` when it is set, since the store's schemas need a session `search_path` that a pooler in transaction mode drops | |
| `HUB_STORAGE=s3` | | the hub's bucket under `HUB_STORE_S3_PREFIX` (default `<HUB_S3_PREFIX>store/`) |

The store reuses the hub's database and bucket settings and has none of its own unless asked:

| Variable | Default | Meaning |
| --- | --- | --- |
| `HUB_STORE` | `on` | Always on since HRN-1795: `off` stops the hub at start, remove the variable |
| `HUB_STORE_DIR` | `<HUB_DATA_DIR>/store` | the SQLite databases and, without S3, the blobs |
| `HUB_STORE_DATABASE_URL` | the hub's database | another database for the revisions, `sqlite:///folder` or `postgres://…`. A Postgres named here is read in the layout of a design-sync center (`ds_rooms`, `r_*`) |
| `HUB_STORE_PG_ROOM_CONNS` | `4` | maximum PostgreSQL connections used for room queries per process, shared across all rooms; ignored for SQLite |
| `HUB_STORE_S3_ENDPOINT` | not set | a bucket of the store's own, with `HUB_STORE_S3_REGION`, `HUB_STORE_S3_BUCKET`, `HUB_STORE_S3_PREFIX`, `HUB_STORE_S3_ACCESS_KEY`, `HUB_STORE_S3_SECRET_KEY` (path style): a design-sync center's blobs, while the hub's other files stay on its disk |
| `HUB_STORE_S3_BUCKET` | `HUB_S3_BUCKET` | another bucket of the same S3 for the blobs |
| `HUB_STORE_S3_PREFIX` | `<HUB_S3_PREFIX>store/` | where in the bucket the blobs are; a blob is `<prefix>rooms/<room>/blobs/<sha[:2]>/<sha>` |
| `HUB_STORE_LEGACY_SPACE` | not set | a space's slug: its library is the room `design` itself, the one a design-sync center kept |
| `HUB_STORE_GC_HOURS` | `0` (off) | how often the leader collects the store as `hub store gc` does with its defaults (below) |
| `HUB_STORE_MAX_UPLOAD_MB` | `0` (no limit) | the biggest file a machine sends in parts, for an installation that wants one (one PUT of a blob takes 50 MiB) |
| `HUB_STORE_PROFILE_ROOMS` | not set | `<user id>=profile-sergey,<user id>=profile-rsk`: the rooms a design-sync center kept people's Claude profiles in, bound by user id (not by email, which an account may merely claim); the person's machines sync those instead of `profile-<user id>` |

With PostgreSQL, budget up to `HUB_STORE_PG_ROOM_CONNS + 8 + 1` Store connections per process:
room queries, the registry/DDL/session-lock pool, and the LISTEN connection respectively. This is in addition
to the hub's other database pools. Prefer a direct endpoint or a session pooler for LISTEN and advisory locks.

`hub check-config` prints where the store is.

## Big files: uploads in parts

A file bigger than one PUT of a blob takes (50 MiB) goes in parts, under the same collection, caller and room. There is
no size limit unless `HUB_STORE_MAX_UPLOAD_MB` sets one.

| Request | Answer |
| --- | --- |
| `GET …/uploads` | `{partSize, maxSize}` (`maxSize` 0: no limit); 404 on an older hub |
| `POST …/uploads {sha, size}` | `{id, partSize, parts, expires, state}`: a new upload, or the caller's one of the same contents under way with the parts it has (a broken upload goes on from the first part missing); `{done: true}` when the room holds the contents; 413 above `HUB_STORE_MAX_UPLOAD_MB`; 429 with 16 uploads under way in the room or 4 of the caller's; 507 when the hub's disk cannot take the file |
| `PUT …/uploads/{id}/parts/{n}?sha=` | 204; parts go in order, each `partSize` bytes (the last one the rest) hashing to `sha`; a part sent again with the same `sha` is 204, one out of order 409; 507 when the disk is short |
| `GET …/uploads/{id}` | `{state, parts, error}`: `open` (receiving), `finishing` or `done` |
| `POST …/uploads/{id}/complete` | 204: the contents are a blob of the room like any other; 202 `{state: finishing}` when that takes more than a few seconds (ask `GET …/uploads/{id}` until `done`; `open` with an `error` means complete again); 409 with the parts missing; 400 when the parts do not hash to `sha` (the upload is dropped) |
| `DELETE …/uploads/{id}` | 204: given up (409 while finishing) |

The hub keeps no copy of a big file on its own disk and reads nothing twice:

- **In a bucket** an upload is a multipart upload of the blob's key: each part is a part of it, and finishing completes
  it, so the bucket joins the parts. The part size grows past 8 MiB (in whole MiB) when a file needs more than 10000
  parts.
- **In a folder** the parts are written at their place in `<dir>/uploads/<room>/<id>`, on the store's disk, and
  finishing renames that file to the blob. Before an upload and before each part the hub checks the disk has room for
  what is left, past 256 MiB kept spare, and answers 507 with how much is needed and free.
- The sha256 of the whole file is carried from part to part (its state is kept with the upload), so finishing only
  compares it with `sha`.

Until it is finished an upload is not a blob: the collection and the gc never see it. An upload no part reached for 24
hours is removed with what it wrote (the hub looks once an hour). The machine's move (`0001-data-to-hub`) sends its big
files this way, and moves the files it skipped as `MIG-TOO-BIG` once the hub takes them.

## The Claude profile

A person's Claude Code profile is a collection of its own, `profile`, and one room per person whatever space the
machine is in: `profile-<user id>`, or the design-sync room `HUB_STORE_PROFILE_ROOMS` binds to their user id. Only the
machines the person made open it; a machine nobody made opens none. The room holds `~/.claude/settings.json`,
`CLAUDE.md`, `keybindings.json` and the `skills`, `agents`, `commands`, `rules`, `output-styles` and `hooks` folders;
never a secret: `.gitconfig`, glab's config and the `RUNTIME_SECRET_CONFIG_DIRS` folders stay out (`.config` is never
walked), as do files that
look like keys (`.env`, `*.pem`, `*.key`), and the settings' environment variables named or valued like a token stay on
each machine. Secrets go through the hub's safe.

The contents are sealed on the machine (XChaCha20-Poly1305, the path bound in) with the room key, which the hub's safe
keeps in the person's folder as `profile-room-key`: the hub's store never sees a profile in clear. A design-sync room
keeps its key: the first machine of the person that still has design-sync's identity
(`agent-*/identity.age` in the folder `RUNTIME_PROFILE_STATE_DIR` names) opens the key wrapped for it (`GET …/collections/profile/keys`)
and puts it in the safe; a room nobody keyed and that holds nothing gets a new key.

A runtime syncs the profile with `RUNTIME_PROFILE_SYNC=hub` (the machine's profile sets it with `profileSync: hub`, and
host-activate then stops design-sync's `design-sync-profile-*` units). It installs and updates the plugins the settings
enable with `claude plugin …` and has the open Claude tabs reload them.

## An existing design-sync center

A hub opens the database and the bucket of a design-sync center as they are, without moving a file: point
`HUB_STORE_DATABASE_URL` at its Postgres, `HUB_STORE_S3_*` at its blobs (`HUB_STORE_S3_ENDPOINT` and the center's keys
when the hub keeps its own files on disk), and name the space whose library it was in `HUB_STORE_LEGACY_SPACE`. The
schema (`ds_rooms`, `r_*`, the same tables and the `design_sync` notify channel) and the blob keys are design-sync 0.7's. The center keeps working beside the hub; the leases of its rooms
are the same. The center's own tokens and members are not read: a machine reaches the store with its hub key.

## Backup, collection, moving

```sh
hub store backup --dir /backup/store        # a copy a hub (or migrate) can start from; blobs are copied by hash
hub store gc --keep 20 --days 30 --dry-run  # count what old revisions and unreferenced blobs would go
hub store gc --keep 20 --days 30            # and delete them (a blob is kept a day after nothing refers to it)
hub store migrate --from /path/to/store --rooms design --into-room design-<space id>
```

`HUB_STORE_GC_HOURS=<hours>` has the hub collect on its own with the same defaults: the leader runs it ten minutes
after it starts leading and then every that many hours, and logs `store gc` with what went. The blobs the hub's own
database refers to (design answers kept for revisions, site files) stay either way. Unset or `0`, collection is left to
the command.

`backup` takes a consistent snapshot of the SQLite databases while the hub keeps writing, then the blobs; with Postgres,
back the database up as you do the hub's ([migrations](migrations.md)) and the bucket with the bucket's own tools.

`migrate` copies another store — the one a runtime kept inside itself (`<data folder>/store`), or another hub's — into
this hub's, revision by revision, blobs by hash, and checks the copy. `--from-db` and `--from-dir` name a source whose
database and files are apart. Running it again copies only what is new.


## Who owns a design entity

HRN-1419; for everyone since HRN-1795, the switch `hub-design-owner` is gone. A design project, a system, a video, a deck are the hub's: the
facts that name them (title, kind, preview, the kit they are built on, the team, the machine whose folder holds the
working copy now) are columns of `design_projects` (migration 0069, columns are nullable, a row made before reads as
kind = `subkind` and working copy = the machine it is under). A machine writes a record of them into the collections
above on every change; the hub takes it only if it is not older than what the hub has, so a machine's old snapshot does not overwrite a newer
edit made in the hub. The library of the hub (`GET <platform>/design/store-library`) lists a recorded
project whether or not its machine is on and whether or not the store has its files. A runtime without a hub keeps the records in its embedded store (SQLite or
Postgres, `RUNTIME_STORE_DB`) and always serves them.

### The runtime writes the records

A runtime puts a record of every library entity into the store once the store is ready: all of them at connect, then a few
seconds after each change of the library and every five minutes (an entity whose record has not changed is skipped).
It does so with a hub and without one. After the first push the runtime checks that the store has as many
as the machine and logs the answer (`design records: …`). `GET /api/platform/design/records-check` on the runtime gives the same check
at any time: `{OK, Counts, Missing, Extra}`, where `OK` means nothing the machine has is missing in the store.

### Editing with the owner machine off

`POST /api/platform/design/store-work-machine` `{"project": "<id>"}`, through a live machine of the person: the hub records that machine as the project's working-copy machine (`workMachine` in the store
library). The files are already in the hub's `design` collection, and the machine's library folder sync unfolds them onto its disk;
the person edits there and every save goes back to the store. Only a person with the edit role (or above) can move the working copy;
a viewer or an unrecorded project gets an error and nothing changes.

### Covers

The cover of a project (the first shot of its last check) is kept apart from the design's revisions, in the `covers` collection:
`<project id>.jpg`, at most 1 MB, with the access of the project (the same filter as the records). A runtime puts it there
together with the records, under a hub and without one. The hub's library points the card's
`cover` at `GET /api/platform/design/store-cover?project=<id>&v=<sha>`, which gives the picture only to a person who may open the
project (a closed project answers 404 like a missing cover). The hub reads a cover by its path
(`Current` + blob) and lists them by the collection's changes.

### Board pictures

The picture of a board the library card shows is drawn by the machine into `.thumbs/` of the project. The newest one drawn of
each board goes to the `thumbs` collection: `<project id>/<first 16 hex of sha1(board path)>.jpg`, at most 1 MB, with the access
of the project. A runtime pushes them with the covers (on a library change and every 5 minutes), reads a file only when its
name changed and writes it only when its bytes did; it draws nothing for the store. A machine that is on answers
`GET /api/<platform>/design/library/thumb` itself, as before. While it is off, the hub
answers that route from the store: the picture only to a person who may open the project, `Cache-Control: private, no-cache`
with an `ETag`, 404 with `no-store` when there is none. The picture may be of an earlier version of the board; pictures of
deleted boards stay in the collection.

### Pair another trusted machine

Both machines must belong to the same person on the same hub. Check the source
first. Enable the profile there, wait for the initial upload, then enable it on
the destination. Each command may ask the owner to approve the change.

```sh
harnessly settings set sync.profile on --why "Sync my personal agent profile on this trusted machine"
harnessly memory status
```

The runtime checks this local choice every five seconds. A deployment that sets
`RUNTIME_PROFILE_SYNC` controls the mode and hides the switch. With the personal
switch, user hooks and the status line follow the profile. A deployment can pin
machine-specific keys with `RUNTIME_PROFILE_LOCAL_KEYS`. Enable only on machines
you trust to run your hooks. Keep credentials in the safe, including any keys
used by scripts. Secret environment variables and login helpers stay local.

The profile covers the Claude files above, user settings.local.json, project
memory notes, user Codex instructions and skills, and Gemini config, rules and
skills. Native Claude subscription data, browser cookies, CLI login files,
private keys, local transcripts and uncommitted changes stay on their machine.
Sign in to each subscription on the new machine. See [chat recovery](resume.md).

### What follows a person to a new machine

| What | How | Where it is told |
| --- | --- | --- |
| API accounts with their keys | the hub's safe, by itself | below |
| connections to trackers, wikis and code hosts with their credentials | the hub's safe, by itself | [connections](../connections.md) |
| MCP services (mail, calendars, own APIs and servers) with their sign-ins | the hub's safe, by itself | [MCP servers as connections](../mcp-connections.md#on-every-machine-of-the-person) |
| Claude's memory notes of the projects that have a folder there | the hub's memory, by itself where the hub keeps it | [memory sync](memory-sync.md) |
| the settings of harnessly itself | the hub, by itself; no safe is needed | [settings sync](settings-sync.md) |
| the Claude profile (settings, skills, agents, commands, hooks) | the store, once the person turns `sync.profile` on | above |

These stay on their machine: Claude sign-ins (`~/.claude/.credentials.json`, `~/.claude.json` and the extra ones), CLI login
files, browser cookies and private keys, which nothing here reads; MCP servers that are programs of the machine, at its own address or in an agent's own config; speech keys; local
servers and accounts with a proxy; the variables, paths and policy of the machine; the folders of the projects themselves. Everything goes
only between machines of one person that the person has accepted in the hub; a machine that is revoked, disabled or
handed over and not accepted gets nothing. Settings → Machines shows the first four in one group, with what did not come
and why.

### API accounts

On machines whose safe is the hub's ([the move](../safe.md#moving-a-machine-to-the-hubs-safe)) the model providers a person connected with a key
(Settings → Providers) follow them by themselves: an account added, changed or removed on one machine is the same on
their others, and a new machine has them soon after it is linked. The list is the record `sys/providers` of the
person's folder in the safe, beside `sys/connections`. It holds names, addresses, models and the names of the keys;
the keys themselves are secrets of the same safe.

**When.** At the start of the runtime (tried again from 5 seconds on, less and less often, until the hub answers), every
five minutes, two seconds after a change on the machine, and when somebody opens the list, at most every 30 seconds.
After a refusal of the hub the machine asks again in 10 minutes.

**In what order.** The machine asks whose it is, reads the record, puts the keys that are only in its own file into the
safe, changes its registry, writes the record, and last deletes the keys of what was removed. A step that fails leaves
the record and the registry as they were. A value the safe has is never replaced by one from a machine's file.

**Which copy wins.** Of two changes of an account the later one. A removal leaves a mark that is kept 180 days and wins
over every change made before it. Only a removal by the person, or one by an agent the person approved, makes a mark: a
missing or unreadable `providers.json`, an empty record or a machine that is off remove nothing anywhere. Two accounts
that machines added on their own for the same server with different keys both stay, under names of their own.

**What stays on its machine**, with the reason in Settings → Providers and in `harnessly settings get sync.providers`:

- a server of the machine or its network, or one without https; an account with its own proxy;
- a launch variable that sends the requests elsewhere, may hold a secret in the open or names a file of the machine;
- a secret given as a `vault:` reference, or one that is only in this machine's file;
- a key that is the sign-in of a Claude subscription;
- an account with a secret that cannot be read on this machine or that the safe does not take, and one whose key is
  limited to some projects: it waits with its reason, and the others go on;
- accounts that were on the machine before it became this person's ([whose data is on it](machine.md#whose-data-is-on-it)).
  `publish` puts them into the list. On a machine that comes back to its first owner their accounts are the ones of the
  list again, as the list has them.

Accounts of the team's [environment](environment.md) are not part of the list, and Claude sign-ins, CLI login files,
browser cookies and private keys are never read for it.

**A key is for one server.** The safe keeps the server with the key, and a key is used only for the server it was typed
or allowed for (`secret-unbound` otherwise). An account that moves to another server gets a secret with a new name, so
machines that have not heard of the change go on with the old pair. In a shared safe the ids of accounts and the names
of keys end in six random hex digits.

**The switch.** On from the start. Settings → Providers has it with the last sync, «Sync now» and the list of what did
not travel; `sync.providers` is the same for the CLI and the agents:

```sh
harnessly settings get sync.providers       # on or off, how the last sync went, what stays and why
harnessly settings set sync.providers off --why "This machine keeps accounts of its own"
harnessly settings set sync.providers publish --why "Put this machine's accounts into the list now"
harnessly settings set sync.providers import --why "Take the accounts of the list now"
```

Off, the machine neither sends nor takes: removing an account that is in the list removes the copy of this machine
only, and its key stays in the safe. So does the key of an account the machine cannot say is in no list (it never read
it, or the hub refuses it). A key typed meanwhile gets a name of its own, and the others go on with theirs until the
switch is on again. The choice is kept over a restart. `RUNTIME_PROVIDERS_SYNC=off` or `on` in the
runtime's environment sets it for the machine and locks the switch. The hub refuses the record where its rollout
switch `providers-shared` is off ([rollout-switches.md](rollout-switches.md)), and the machine's agent refuses it while
its kill switch is on or its `policy.toml` refuses keys.

**Older versions.** With a hub or an agent that cannot say whose machine it is nothing moves by itself: `publish` there
and `import` here still work by hand. The list has version 2. An older machine cannot read version 2: its import says
the list is invalid and changes nothing. If it publishes, it replaces the record with an array, and the next newer
machine writes its merged list back. A record of a later version than the machine knows is left alone.

To manage team-wide providers, repositories and access rules use the [environment](environment.md).
