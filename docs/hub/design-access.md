# Design access and share links

Sinopia projects on a machine have owners, members and team levels, and a guest link can show a project (or some of its
pages) to someone without an account. The hub keeps these records; the machine's runtime enforces them.

## Who may do what

- The person who makes a project owns it. A project not stored yet answers `edit` with no right to manage it.
- A stored project is open to the space at the deployment's team level (`HUB_DESIGN_DEFAULT_TEAM_LEVEL`, `none` by
  default) until its owner changes that (`view`, `comment`, `edit`, `none`). Editors may share; only the owner and
  managers change the team level and members.
- What a role may do is the hub's one table (docs/hub/resource-access.md, `resaccess/can.go`), given to the page as
  `can`. A steward of the home team (its lead, the admin of its organization) is a manager there: may share and edit.
- The team level counts only for the people who may open the machine the project is recorded on: with
  `HUB_ACCESS_ENFORCE=on` a private machine (its access list, or the owner's rule `own-work` for a role) keeps its
  projects out of everyone else's library, snapshot and store reads. The owner, a grant by name and a grant to a team
  still open the project; with `off` and `warn` nothing changes.
- Every member of the machine's space appears in the snapshot the hub pushes to the machine
  (`hubproto.OpDesignAccess`); a person missing there gets nothing on a known project. The snapshot is pushed when the
  machine connects, after every change (debounced), when grants run out, and every five minutes.
- The machine reports projects made, claimed and deleted with a `design` event; the hub records a made or claimed one
  under the person the owner file names when that person may open the machine, otherwise under the machine's person. A
  delete counts only from a machine whose person (who enrolled it) owns the project; the address in the event is not
  looked at. A person who owns a project but did not enroll the machine deletes it there, and the hub's
  record stays.

The page's API stays where it was: `/m/<id><platform api>/design/access/...` answered by the hub, with the same request
and response shapes as before. The hub checks that the person may open the machine first, as for every machine path.

## A library in the hub's store

With the hub's store ([store](store.md), always on) a project is the space's, not one machine's: its rows are
found under whichever machine of the space recorded it, the access dialog of any machine of the space changes the same
rows, and every machine of the space gets the snapshot again after a change. The store gives a machine only the projects
its person has a role in and takes its writes only to those they may edit.

A project the store holds but the hub has no row for (made before the hub kept access, or on a machine that never
reported it) is closed on a new installation: the store gives it to no other machine, and the runtime leaves it only to
the machine's own person (unless its owner file names someone else). A new folder may still be written, so a machine can
start a project before the hub records it; a folder that holds another person's revisions takes no new files from the
others ([store](store.md#who-gets-which-project)). An installation that had accounts before this default keeps such projects
open to everyone of the space until `HUB_DESIGN_UNRECORDED=closed` says otherwise; `open` or `closed` in the variable
always wins over what the installation started with.

A `design` event does not record a project whose folder in the store holds a revision written by anyone but the
machines of the sender's person: such a folder waits for `HUB_DESIGN_REGISTER`. The store knows a writer by
its machine's name, so a name that two people's machines of the space share counts as another's.

A record belongs to the space and outlives its machine. A revoked or removed machine's rows keep counting
(a live machine's row of the same project goes first), the library lists them, and the owner's delete from another of
their machines takes them. When a machine moves to another space, its rows stay behind under a revoked stand-in of it
(same name, maker and access list), with their people, requests, invitations and guest links; the moved machine takes a
copy of each project's row and its people named by address, unless the new space has a record of that project already.

## Personal projects by default

A deployment where people bring their own machines and expect each project to stay theirs until they share it:

1. `HUB_DESIGN_DEFAULT_TEAM_LEVEL=none`: every project recorded from now on is personal (owner only) until its owner
   opens it to the team. Projects recorded before keep their level.
2. `HUB_DESIGN_REGISTER=dry-run` (needs the store): at start the hub walks the design library of every space and logs,
   for each project without a row, who would own it (the person its owner file names when they may open the machine,
   else the person of the machine that first wrote it), at which level, and what it could not settle. Nothing is
   written.
3. `HUB_DESIGN_REGISTER=apply`: the same, writing the rows (a `register` line in each project's log). A project with a
   row is never touched, so the step can stay on; every start only adds what is new.
4. `HUB_DESIGN_UNRECORDED=closed` once the report shows nothing left unregistered.

## Where a project lives

Two things are apart: **where a project lives** and **which machines hold a copy**.

| State | Where the files are | Who reads it |
|---|---|---|
| **On the machine** (`placement = machine`) | only the owner's machines | the owner. The hub keeps the row (title, owner), not a file; a grant made meanwhile counts once it is in the hub |
| **In the hub** (`placement = hub`, or NULL for every older project) | the owner's machines and the hub's store | whoever has access: they read it from the hub, whatever machine of the owner is on |
| **Taken to work** (a mark of a machine, `design_copies`) | plus that machine | an editor who pressed «Взять в работу» |

**Copies.** With copies `auto` a machine gets every project its person has a role in, as before. With `demand` it gets its
person's own projects and those taken to work; the others open from the hub (the store's view marks them `Away`: not
shown to the machine, no writes taken from it). «Убрать с машины» drops the mark; the folder sync removes an unedited
copy as it does when a role is taken away.

**On the machine.** The store takes no file of such a project but its owner file, and no cover or board picture; a
record (title, kind) still goes. Where the space's rule keeps new projects on the machine, or any project of the space
is there, the store *holds*: its changes name the projects the machine may send (`Changes.Holds`, `Changes.Sends`), a
project the hub has not recorded sends only its owner file, and a runtime that does not send `X-Store-Holds` (older than
this) is refused the design, covers and thumbs collections with 426: it would upload contents before the hub could
refuse the commit. The new runtime sends nothing before the store said what.

**Moving.** Only the owner moves a project (`POST <platform>/design/store-placement {project, placement}`; the page asks
first in the share dialog). Into the hub, the owner's machine sends its files as soon as the store lists the project.
Back to the machine, the hub deletes the project's files, cover and pictures from the store's current state and the
copies others took; the store's history keeps the old revisions, readable by nobody but the owner, and what people saw
or copied is not recalled. `GET <platform>/design/store-placement?project=` answers where it lives and what the person
may do; `POST`/`DELETE <platform>/design/store-copy` takes or drops a copy (an editor, a manager or the owner).

**The rule.** The organization's settings («Настройки организации» → «Проекты Sinopia», `orgs.design_policy`) say where a
new project lives and which copies; an empty field takes the installation's: `HUB_DESIGN_POLICY=<machine|hub>/<demand|auto>`,
or, unset, `machine/demand` on a new installation and `hub/auto` on one that had people before (kept in
`instance_defaults`). Projects already in the hub stay there; switching copies to `demand` removes the unedited copies
of others' projects from the machines.

## Guest links

A link is `https://<HUB_DESIGN_SHARE_URL host>/s/<token>`. It shows the whole project or chosen pages (matched by page
path) read-only. A link to chosen pages also refuses what tells of the others: `canvas.json`, the `.ts` and
`.tsx` page sources under `pages/`, and any other script or data there, or a `.ts`, `.tsx` or `.jsx` file elsewhere,
that no chosen page names. With a library in the store the access dialog of any machine of the space lists, changes and revokes
the project's links, whichever machine's page made them. Revoking a link makes it answer `410` at once; restarting the hub or the machine changes nothing.

The share host is a separate origin so a guest page never runs next to the hub's session. On it the hub serves only
`/s/...`: no hub API, no machine paths. A guest's requests are limited per address (an IPv6 one by its /64);
`X-Forwarded-For` names it only when the connection comes from `HUB_TRUSTED_PROXIES`, so the proxy in front of the share
host belongs in that list, or all guests share its limits.

A link lives while its maker may share the project: when they are removed from the project's space or their account is
switched off, the link answers `410` as a revoked one, even if the project still names them its owner. It
opens again if they come back. Someone who is no member of a space is in none of its teams.

### General access

«Общий доступ» in the share dialog is the client link, the way Google Docs has it: «Доступ ограничен» or «Все, у кого
есть ссылка» with a level, view or comment. On, it is a guest link like the others (the guest reads the store, the
owner's machine is not asked), marked `general`, never listed among the links; the dialog's «Копировать ссылку» copies
its address. `PUT …/access/design/<project>/general {level}` sets it, a manager or the owner only: `none` revokes it and keeps the row, so switching
it on again opens the same address. The apps' checks stop it as any live link. Documents and boards have the same row
(docs/hub/resource-access.md).

**A guest is served from the hub's store and nowhere else.** The hub never reads the owner's machine for a
guest, so a guest link works with the machine off, and a guest's request cannot reach a machine's runtime or tunnel
(the hub asks the machine for a guest token only for the owner's own checks when a link is made). The hub puts the
revision into a folder of its own (`<data>/design-view`: each blob read from the store once and linked into every
revision that has it) and answers with the runtime's own code for a guest read. A live link shows the project's newest
revision, a pinned one the store revision it was made at (`0000…<rev>` in hex). `/s/<token>/version` is the version the
link shows, and `/s/<token>/events` streams `event: rev` each time a live link's project gets a newer revision (the
guest page loads the board again); a pinned link answers `204` there. What the store cannot serve is told to the guest
in a page of its own, never as «the machine is unavailable»:

| Case | Status | Guest sees |
| --- | --- | --- |
| the project is not in the store yet (the machine's sync has not put it there) | `404` | «Проект ещё не опубликован» |
| a link pinned to a version of git, made before the library moved to the store | `410` | «Ссылка устарела, попросите владельца поделиться заново» |
| the store did not answer | `503` | «Попробуйте позже» |

Making a link: a live link is made even when the project is not in the store yet (it opens as soon as the machine's
sync has put the project there); a pinned link needs the project in the store, since it pins one of its revisions, and
answers `409 not_published` otherwise. The owner's own checks (may a link be made, the apps' check, a static snapshot's
capture) still ask the machine when it is on; a guest never does. So a runtime that fails `harnessly doctor share`
(gVisor and other sandboxes, SHR-204) does not stop a link (GitHub #187): the runtime itself
still serves no guest path, and the guest reads the store's copy. Only without a store, where the machine would serve
the guest, does such a runtime answer `409 share_unsafe_runtime` with what to run instead. A static snapshot is the
exception: it is captured on the machine, so an unsafe runtime refuses it either way.

A file of a link pinned to a store revision never changes, so the guest's browser keeps it for good
(`Cache-Control: private, max-age=31536000, immutable`); the guest page's own assets are hashed and kept the same way.

### The team's read and edit through the hub

Under any machine of the space the person may open (it only names the space; it may be off, and so may the
author's), `<platform api>/design/store/<project>/` reads and writes the project in the store with the person's role
from the hub's tables: `head` (`{version, rev}`), `events` (the same stream as a live link), `index.json` and
`f/<path>` (the boards at the newest revision, as a guest link reads them), and `PUT`/`DELETE file/<path>` for a file
of the project's folder (an editor; `.owner.json` only by the owner) with `X-Store-Base`, the file's revision the edit
was made on (`0` for a new file). A stale base answers `409 {"code":"conflict","rev":<the file's revision now>}`. The
write is a revision of the store under the person's e-mail and the machine `hub`, and every machine of the space takes
it as it takes any other's.

### The library without the machine

`GET <platform api>/design/store-library` (under any machine of the space the person may open; it may be off) is the
person's library as the store has it: every project the hub has a row for and the person has a role in, in the shape of the machine's v2 library
(`artifacts`: title, boards, kind, owner, role, the time of the newest revision), and their own shelves from
`.folders/` (`layout`). A personal project of someone else is not listed. What only the machine knows is not there and
`missing` names it: the library server and its boards' pages, the chats, the agents and claims, the checks, the pins.
The page asks it when the machine has not answered the library in 1.5 s (or refused): it shows the hub's copy with a
quiet line, keeps the last copy that came, and opens a project's board read-only from `design/store/<project>/f/...`.
A new project, an import and the agents wait for the machine.

### The editor's saves and the deck's PDF

The deck and video editor's saves of a recorded project in the store go to the hub, whether the machine the page runs
over is on or not: `deck` settings, notes, patch, comments and the PDF switch, `video` settings, scene, overlay and
comments (`designview.EditRoutes`). The hub checks the role in its tables, runs the runtime's own handler on a working
copy of the project as the store has it (`<data>/design-view/edit`), and commits what changed on top of the revisions it
read; a file changed meanwhile answers `409 {"code":"conflict"}`. Reading the deck's or video's state stays the
machine's while it is on (it knows the recordings and exports running there) and is the hub's when it is off. A
recording, an export, the model's tidy of notes and a slide from a kit need a live process and stay the machine's.

A deck's PDF for guests is built by any machine of the space whose person may edit the deck, one at a time: the one
holding the store's lease `pdf/<project>` (two minutes, refreshed while it builds). Whether the PDF is behind is the
store's newest revision of what it is made of against the revision written beside it (`.media/published/deck.pdf.rev`),
not the files' times. The published files sync, so the hub serves the PDF to guests with every machine off.

## A project shared with another space

A project shared by email with a person who is no member of its space (another tenant) reaches them too.
Only a personal grant crosses spaces: their email among the project's people, or an invitation they accepted. The team
level, a team grant and the space level stay inside their space.

- The project is a card of its own in the person's library under a machine of their own space, named by its card key.
  It is read from the hub's store of the owner's space only: neither the person's machine nor the owner's takes part.
- It opens read-only, whatever role the owner gave: writes through the hub answer `403`, and the access view shows the
  role `view` without the project's people, invitations or settings.
- A revocation closes it at once, and the library's long poll wakes on a grant or a revocation in any space.
- An invitation link of another space leads the person into their own workspace (or a machine of their own) and opens
  the card after they accept.
- The page's address and the address «Поделиться» copies carry the card key (`?card=`), so a link names the holder's
  copy even when several spaces shared a project of the same slug (GitHub #186).

## A machine of a closed cluster

An observe link (`AGENT_HUB_OBSERVE_FILE`) changes nothing of its machine, so by default it refuses the design
operations and opens no tunnel. The machine's operator hands the designs' access to the hub with `AGENT_HUB_DESIGN=on`
in the agent's environment. The link then:

- relays `design.access` and `design.public.token` to the runtime and passes its design events to the hub;
- opens tunnels that end at a filter of their own, which lets through only `GET` and `HEAD` of
  `/m/<id>/api/<name>/design-public/<project>[/<file>]` with no query and no cookie, and hands them to
  `<AGENT_RUNTIME_PLATFORM_API>/design-public/...`; anything else is `403 machine_policy`;
- keeps every other refusal: no runtime session, keys, logins, installs or limits, and the cluster's tunnels go where
  they went.

The snapshot the hub keeps replaces the one in `design-access.json`, so the cluster must stop writing it for that machine
before the switch is turned on.

## Moving the access from a cluster's gateway

A cluster whose gateway kept the designs' access (the platform's: `resources`, `resource_members`, the invites and the guest
links) hands it to the hub in one step, for everyone: `hub design import-gateway`, or the same at the hub's start with
`HUB_DESIGN_IMPORT_GATEWAY=dry-run|apply` as a release step. It reads the gateway's database and:

- copies every project into the rows of the space whose library holds them (`HUB_DESIGN_IMPORT_SPACE`, else
  `HUB_STORE_LEGACY_SPACE`), under its owner's machine of the space (the oldest; else `HUB_DESIGN_IMPORT_DEFAULT_MACHINE`
  or the space's oldest machine): its people, its teams' grants (a gateway team is the hub team named in
  `HUB_DESIGN_IMPORT_TEAMS`, else the `general` team of the space whose slug is the team's or `<team>-team`; a team the
  hub lacks makes the project personal), the requests, the invites, the guest links with their views and comments. A
  link's sealed address is the gateway's: the link keeps opening and cannot be copied again;
- moves each project once: a `gateway_import` line of its log marks it, so a later start changes nothing and what was
  changed in the hub since stays. A project the hub knows keeps its own row and gets only the rows it lacks, and one
  whose owner was handed to the hub before is kept as it is;
- finds the hub machine of every person × machine of the gateway (`runtimes`): the one machine of the space the person
  made whose name is `<prefix><machine>` or starts with `<prefix><machine>-` or `<prefix><machine>.` (the prefix is
  `HUB_DESIGN_IMPORT_MACHINE_PREFIX`, `--machine-prefix`; none by default), or the one named in
  `HUB_DESIGN_IMPORT_MACHINES` (`person@example.com@runner-2=<id>`). A pair with none or with several is reported and
  left with the gateway;
- with `apply` and no project failed, hands the found pairs over: a row of `hub_design_machines` and the pair's
  `hub-access` switch, after which the gateway stops writing the pair's `design-access.json`. A row or a switch that is
  there already, one turned off on purpose included, is left as it is.

A dry run does all of it in transactions it rolls back and writes nothing into the gateway. Both print the report:
each project with what moved, each pair with its machine or why not. The agents of the handed pairs then need
`AGENT_HUB_DESIGN=on`: until they get it they keep the last snapshot the gateway sent.

## Settings

| Variable | Where | Meaning |
| --- | --- | --- |
| `HUB_DESIGN_SHARE_URL` | hub | Origin of the guest links, e.g. `https://share.example.com`. A DNS record and certificate for it pointing at the hub. Empty: links are off, the share dialog says so and offers only invitations with a sign-in |
| `HUB_DESIGN_SHARE_ALIASES` | off | Comma-separated origins that used to carry the guest links (`https://old-share.example.com`). On them `GET`/`HEAD /s/<token>…` answers `307` to the same path on `HUB_DESIGN_SHARE_URL` (`no-store`, no referrer), everything else is `404`, so links already handed out keep opening. Needs `HUB_DESIGN_SHARE_URL`; an origin must differ from the hub's, the share origin and `HUB_APPS_GUEST_URL` |
| `HUB_DESIGN_DERIVED` | off | `on`: what the hub works out from one revision of a design project (a board's page, the list of the boards, a file) is kept in the store and the database (`design_derived`) and given from there by every replica, with the blob's hash as the validator (`304`); a replica that has just started does not put the project into a folder for the first guest. Off: every replica lays the revision out, as before |
| `HUB_DESIGN_SHARE_DOCS` | off | `on`: a document's guest link (`/d/<token>`, needs documents and their access on) opens on the share host and its aliases too, under the address it was handed out at. The page sets its own sandbox and the hub's session is not on those origins. Needs `HUB_DESIGN_SHARE_URL` |
| `HUB_DESIGN_PLATFORM_API` | hub | Platform prefix of the runtimes, default `/api/platform` |
| `HUB_DESIGN_DEFAULT_TEAM_LEVEL` | `none` | Team level of a newly recorded project: `none`, `view`, `comment` or `edit` |
| `HUB_DESIGN_UNRECORDED` | `closed` on a new installation, `open` on an older one | `closed`: a stored project the hub has no row for goes to no other machine and only to its machine's person |
| `HUB_DESIGN_REGISTER` | off | `dry-run` or `apply`: at start, give every stored project without a row an owner and report personal vs team. |
| `HUB_DESIGN_IMPORT_GATEWAY` | hub | `dry-run` or `apply`: the move from the gateway at start; with `HUB_DESIGN_IMPORT_GATEWAY_URL` (its Postgres), `_SPACE`, `_TEAMS`, `_MACHINES`, `_DEFAULT_MACHINE` |
| `AGENT_RUNTIME_PLATFORM_API` | machine | Where the agent reaches the runtime's platform API (default `<runtime>/api/platform`) |

The hub keeps only a hash of each link's token: a stolen database does not open the links.

## The access dialog

The newer «Share» dialog speaks `/m/<id><platform api>/access/design/<project>` (and `/access/me`,
`/access/directory?q=`); the hub answers it from the same records and rules as the older routes:

- `GET` is the view: the person's role, whether they run the access, the owner, the home team and its level, and for
  those who run the access the grants to people and teams, the open requests and the links. On a hub without guest
  links (no `HUB_DESIGN_SHARE_URL` and no static snapshots) it has `guestLinksOff: true` instead of the links: the
  dialog says they are not set up and calls the invitations, which need a sign-in, by their name.
- `PUT team`, `PUT grants/user/<email>`, `PUT grants/team/<id>` (and `DELETE`), `PUT settings` (`editorsCanShare`,
  owner only), `POST owner` (hand the project over), `GET log`.
- `POST requests` asks for `comment` or `edit`; `POST requests/<id>` allows (with a role and a term) or denies.
- `GET`/`POST links`, `PATCH links/<id>` (`disabled` switches a link off and on), `GET links/<id>/address` (the
  address again), `POST links/<id>/address` (a new address; the old one stops opening at once).

The directory lists the people and teams of the machine's space only, and nothing to someone outside every team. Other
kinds than `design` are not answered, so the page keeps its older dialog for them.

Signed-in invitations grant a role only for the lifetime of both the invitation and the recipient's grant. A team-only
invitation also requires current membership in that team, including after the recipient first opens the link.
Revocation and expiry do not remove independent grants. The library shows the effective role, its source and its expiry.

## Notifications

With mail set up (`HUB_SMTP_URL`), a request for access mails the owner and those who may share the project, with a link
to the project's requests; a decision mails the person who asked. Nobody is mailed about their own action.

## Kept addresses

A link's address is kept sealed (AES-256-GCM, a key derived from `HUB_SECRET_KEY` or the `secret_key` file of the data
folder), so it can be copied again from the dialog. A hub whose key changed cannot open the older addresses: those
links keep opening, and a new address is issued from the dialog when one is needed.
