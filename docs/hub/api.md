# Hub contract

For agent access through the CLI and Go SDK see [Manage the hub from a chat](management.md).

Everything the hub, the machine agent and the hub UI agree on. When code and this file disagree one of them is wrong:
change both in the same commit. Background: [architecture.md](architecture.md); the machine side in
[machine.md](machine.md); running a hub in [deploy.md](deploy.md).

Conventions:

- JSON in and out, UTF-8, `camelCase` keys. Times are RFC 3339 strings in UTC (`"2026-10-26T09:00:00Z"`) on the hub
  API, epoch milliseconds (`number`) on the agent link. Sizes are bytes (`number`).
- Ids are 20 characters `[a-z2-7]`. `jobId` and `loginId` are 32 lowercase hex characters made by the hub.
- `?` in a type means optional (may be absent); `| null` means present and maybe null.
- Human texts in errors are Russian (the UI may show them as is); the UI decides by `error`, never by `message`.

The new hub (organizations, money, limits, analytics) has its parts in files of their own, each with TS types and mock
fixtures in `web/app/hub-api/`: [orgs.md](orgs.md) — organizations, tenants, teams, roles, the journal;
[usage.md](usage.md) — what a machine reports to the hub about spend; [analytics.md](analytics.md) — overview, spend,
KPI, signals, changes, `/api/me/*`; [limits.md](limits.md) — limits and how a machine applies them;
[environment.md](environment.md) — the skills, MCP servers, repositories and documents a team's machines get, and the catalog they come from.

## Hub HTTP API

### Errors

Every non-2xx answer of `/api/*` and `/agent/*` is

```json
{ "error": "invalid_code", "message": "Неверный код", "details": { "attemptsLeft": 2 } }
```

| HTTP | `error` | When |
| --- | --- | --- |
| 400 | `invalid_request` | malformed JSON, missing or bad field (`details.field`) |
| 400 | `invalid_code` | wrong email code (`details.attemptsLeft`) |
| 401 | `unauthenticated` | no or expired hub session |
| 403 | `forbidden` | signed in, not allowed (not a member, member not owner) |
| 403 | `cross_site` | a change request failed the same-origin check or is not `application/json`; also a request to `/m/<machine>/…` that a page of another origin made (anything but the navigation of a whole page) or a frame of another origin |
| 403 | `signup_closed` | `HUB_SIGNUP=invite` and no account or invite for this email (an invitation addressed to an email counts only once that address is proved) |
| 403 | `first_account_unverified` | no administrator is named and the first account has not proved its email: sign in with the code from the mail |
| 403 | `machine_policy` | the machine's local policy refused the operation (`details.op`) |
| 403 | `machine_untrusted` | path mode (no `HUB_RUNTIME_DOMAIN`): the machine was not connected by an instance administrator, so it may not run on the hub's origin (`/m/<id>/…`, `GET /api/machines/<id>/open`) |
| 404 | `not_found` | |
| 409 | `conflict` | slug taken, last owner, last sign-in method, a login already running (`details.reason`) |
| 409 | `account_exists` | an unverified-email provider (Yandex) met an existing account |
| 410 | `expired` | code, challenge, invite or registration code expired or used up |
| 422 | `provider_off` | the auth provider or connect way is not configured |
| 429 | `rate_limited` | `details.retryAfter` seconds; also `Retry-After` header |
| 502 | `machine_offline` | the machine has no link right now |
| 502 | `machine_error` | the agent answered an error (`details.agentError`, its text) |
| 504 | `machine_timeout` | the agent did not answer in time (15 s unless stated) |
| 500 | `internal` | |

### Shared types

```ts
type User = { id: string; email: string; name: string; isAdmin: boolean; createdAt: string };
type Role = 'owner' | 'member';
type SpaceRef = { id: string; slug: string; name: string; role: Role };
type Space = SpaceRef & { createdAt: string; onboardingStep: OnboardingStep };
type OnboardingStep = 'machines' | 'agents' | 'access' | 'done';
type Profile = 'dir' | 'container' | 'full';
type Provider = 'claude' | 'codex' | 'gemini';

type Machine = {
  id: string;
  spaceId: string | null;
  name: string;               // defaults to hostname; owner may rename
  hostname: string;
  os: 'linux' | 'darwin';
  arch: 'amd64' | 'arm64';
  unixUser: string;
  profile: Profile;
  via: 'command' | 'ssh' | 'local' | 'container';
  status: 'pending' | 'online' | 'offline';
  connectedAt: string | null;
  lastSeenAt: string | null;
  agentVersion: string;
  encKey: string;             // X25519 public key, base64 (std, padded), 32 bytes
  policy: Policy | null;      // last reported by the agent
  preflight: PreflightReport | null;
  agents: AgentStatus[];      // claude, codex always; gemini always as { provider: 'gemini', soon: true, ... }
  proxy: ProxySummary;
  env: string[];              // names of delivered secrets, sorted
  createdAt: string;
};
```

`Policy`, `PreflightReport`, `AgentStatus`, `ProviderCheck`, `ProxySummary`, `Job`, `Login` are the agent link types
below, passed through by the hub unchanged except times converted to RFC 3339 strings.

### Public

| Method, path | Request | 200 response |
| --- | --- | --- |
| `GET /healthz` | | `{"ok":true,"version":"…"}` |
| `GET /readyz` | | `{"ok":true}` once the database answers and migrations ran; 503 otherwise |
| `GET /api/config` | | `Config` |
| `GET /api/capabilities` | | `{server:"hub", capabilities:[{id, status: on｜off｜needs_config, reason?, configure?}]}`: what this hub does, open like `/api/config`; the runtime answers the same shape |

```ts
type Config = {
  version: string;
  publicUrl: string;                  // HUB_PUBLIC_URL, no trailing slash
  agentUrl: string;                   // HUB_AGENT_URL: where machines reach the hub; equals publicUrl when unset
  edition: 'self-hosted' | 'cloud';
  signup: 'open' | 'invite';
  auth: {
    email: { mode: 'smtp' | 'log' };  // always on; 'log' = code goes to the hub log
    passkey: boolean;
    github: boolean;
    yandex: boolean;
    oidc: { id: string; name: string }[];
  };
  connect: {
    local: { available: boolean };    // a registered, unclaimed local machine exists (self-hosted only)
    command: true;
    ssh: { available: boolean; publicKey: null }; // publicKey is always null: the key is the space's, GET /api/spaces/{id}/machines/ssh
    teleport: false;
  };
  profiles: { dir: true; container: boolean; full: true };
  runtimeMode: 'path' | 'subdomain';
  termsUrl: string | null;            // HUB_TERMS_URL; the sign-up line about terms shows only when set
  orgs: 'off' | 'on';                 // HUB_ORGS: whether organizations are switched on (docs/hub/orgs.md)
  features: string[];                 // flags the instance itself has on for every organization (see «Feature flags»)
};
```

### Auth

After a successful sign-in every flow answers `SignedIn` and sets the session cookie:

```ts
type SignedIn = { user: User; isNew: boolean; next: string }; // next: '/new' (no space yet), '/s/<slug>' or the asked `next`
```

| Method, path | Request | Response | Errors |
| --- | --- | --- | --- |
| `POST /api/auth/email/start` | `{ email, intent: 'signin' \| 'signup' }` | 200 `{ resendAfter: 60, expiresIn: 600 }` — same answer whether the account exists or not | 400, 403 `signup_closed`, 429 |
| `POST /api/auth/email/verify` | `{ email, code }` (6 digits) | 200 `SignedIn` | 400 `invalid_code`, 410 `expired` (TTL 10 min or 5 wrong tries), 429 |
| `POST /api/auth/passkey/login/begin` | `{}` | 200 `{ challengeId, publicKey }` — `publicKey` is `PublicKeyCredentialRequestOptions` JSON (base64url buffers, as go-webauthn emits), discoverable credentials, `userVerification: 'preferred'` | 422 `provider_off` |
| `POST /api/auth/passkey/login/finish` | `{ challengeId, credential }` — `PublicKeyCredential.toJSON()` | 200 `SignedIn` | 400, 410, 401 `unauthenticated` (unknown credential) |
| `GET /api/auth/oauth/{provider}/start?intent=signin\|signup\|link&next=/path` | | 302 to the provider; sets a short cookie bound to the state (`__Host-hl_oauth`, Path=/, on https; `hl_oauth` without https) | 422 `provider_off` (as a redirect to `/signin?error=provider_off`) |
| `GET /api/auth/oauth/{provider}/callback` | provider's `code`, `state` | 302 to `next` (default `/new` or `/s/<slug>`), session cookie set | 302 to `/signin?error=<code>` with `account_exists`, `expired`, `signup_closed`, `oauth_failed` |
| `POST /api/auth/logout` | `{}` | 204, cookie cleared | |
| `POST /api/auth/logout/all` | `{}` | 204, cookie cleared: every session of the person ends, on every device and on the machines they had open | 401 |
| `PUT /api/admin/users/{userId}/disabled` | `{ disabled: boolean }` | `{ disabled }`: an administrator of the installation switches an account off or back on. A switched-off account loses every session at once and cannot sign in (403 `account_disabled`); its rows stay | 404 for anyone else; 409 `own_account` |

`{provider}` is `github`, `yandex` or `oidc-<id>` for each id in `HUB_OIDC_PROVIDERS`. The callback URL to register
with a provider is `<HUB_PUBLIC_URL>/api/auth/oauth/<provider>/callback`. `intent=link` requires a session and links the
identity to the current user (`next` defaults to `/settings`).

Provider details the hub follows: GitHub — scopes `read:user user:email`, the primary verified email from
`/user/emails`, subject = numeric user id. Yandex — `https://oauth.yandex.ru/authorize`, token at
`https://oauth.yandex.ru/token`, profile from `https://login.yandex.ru/info?format=json` (`id`, `default_email`,
`real_name`), email treated as unverified. OIDC — discovery from the issuer, PKCE S256, `nonce`, scopes `openid email
profile` unless `HUB_OIDC_<ID>_SCOPES`, `email_verified` honoured.

### Proxy sign-in

When the hub stands behind a proxy that has already signed the person in with its own identity provider, the proxy can
pass the provider's signed token in a header and the person needs no hub sign-in. It is off unless
`HUB_PROXY_JWT_JWKS_URL` is set.

- The token is read only on requests whose `Host` is `HUB_PROXY_JWT_HOST`, whatever the peer's address. The hub takes
  the header off every request it forwards to a machine or a preview.
- It is checked on every request: the signature (RS256 or ES256) against the provider's key set at
  `HUB_PROXY_JWT_JWKS_URL` (kept for an hour; an unknown `kid` refetches it, at most once in 30 seconds), `exp` and `nbf`
  with a small leeway, `aud` against `HUB_PROXY_JWT_AUDIENCE` and, when set, `iss` against `HUB_PROXY_JWT_ISSUER`. A
  token that fails any check is no one: the request is unauthenticated (401), it does not fall back to a cookie.
- The person is found by the verified email (`HUB_PROXY_JWT_EMAIL_CLAIM`, default `email`; `email_verified: false` is
  refused). An unknown email gets an account only when `HUB_SIGNUP=open`; otherwise 403 `no_account`. The account keeps
  an identity with provider `proxy`.
- No cookie is set and no session is stored. Because the header is sent by the browser on every request of the proxy's
  site, including cross-site ones, a state-changing request still needs the CSRF proof when the token travels in
  `Authorization`.

### Me

| Method, path | Request | Response |
| --- | --- | --- |
| `GET /api/me` | | 200 `{ user: User, identities: { provider: string; email: string }[], passkeys: Passkey[], spaces: SpaceRef[] }`; 401 when signed out (the UI's "am I signed in" check) |
| `PATCH /api/me` | `{ name }` | 200 `{ user }` |
| `POST /api/me/passkeys/begin` | `{}` | 200 `{ challengeId, publicKey }` (`PublicKeyCredentialCreationOptions`, resident key required) |
| `POST /api/me/passkeys/finish` | `{ challengeId, credential, name }` | 200 `{ passkey: Passkey }` |
| `DELETE /api/me/passkeys/{id}` | | 204; 409 `conflict` (`last_method`). The person's other sessions end: only the one that removed the passkey stays |
| `DELETE /api/me/identities/{provider}` | | 204; 409 `conflict` (`last_method`). The person's other sessions end |

`type Passkey = { id: string; name: string; createdAt: string; lastUsedAt: string | null }`

The person's devices (switch `hub-devices`, all 404 while it is off; [devices.md](devices.md)):

| Method, path | Request | Response |
| --- | --- | --- |
| `GET /api/me/devices` | | 200 `{ devices: Device[], grants: string[] }` (`grants`: every right a device can hold) |
| `POST /api/me/devices` | `{ name, os, arch, publicKey }` (Ed25519, base64) | 200 `Device`; session only, 403 with a personal token; 409 `too_many_devices` past 20 |
| `PATCH /api/me/devices/{id}` | `{ name?, revoke?: string[] }` | 200 `Device`; a revoked right stops at once and reaches the app by `device.revoke` (in `pending` while it is offline) |
| `DELETE /api/me/devices/{id}` | | 204; the device's link closes with 4010 |

`type Device = { id: string; name: string; os: string; arch: string; shellVersion?: string; online: boolean; grants: DeviceGrants; rights: string[]; tools: string[]; pending?: string[]; createdAt: string; lastSeenAt: string }`,
`type DeviceGrants = { screen?: boolean; browser?: boolean; files?: string[]; apps?: boolean; clipboard?: boolean }`.
`rights` are those both the hub and the app hold; `tools` are what an agent may call now.

The person's numbers are described in [analytics.md](analytics.md#the-person-apime): `GET /api/me/usage`, `/api/me/sessions`,
`/api/me/kpis`, `/api/me/kpis/{kpi}/series?org=` and `/api/me/week?org=` (chats and MRs of the last 7 days; HRN-633).

### Spaces and invites

| Method, path | Who | Request | Response |
| --- | --- | --- | --- |
| `POST /api/spaces` | any | `{ name }` (1–60 chars) | 201 `{ space: Space }`; slug made from the name (transliterated, `[a-z0-9-]{3,40}`, suffix `-2`… when taken) |
| `GET /api/spaces/{spaceId}` | member | | `{ space: Space }` |
| `GET /api/spaces/by-slug/{slug}` | member | | `{ space: Space }` |
| `PATCH /api/spaces/{spaceId}` | owner | `{ name?, onboardingStep? }` | `{ space: Space }` |
| `POST /api/spaces/{spaceId}/delete` | owner, or an instance administrator | `{ confirm: string, withMembers?: boolean }`: `confirm` is the space's name, exactly | 200 `{ deleted: true, removed: { [table]: rows } }`. Deletes the space with everything in it, in one transaction: documents and their comments, access rows and guest links, designs, sites, machines with their history, uploads, usage and sessions, provider accounts, limits, roles, environment settings, teams, invitations, memberships and the space's own journal. The list is `store.SpaceCascade`; a table that is in neither it nor the list of kept tables fails the tests. 400 `invalid` (`confirm`) when the name does not match; 409 `space_has_members` (`details.members`, `details.withoutOtherSpace`) when other people are in the space and `withMembers` is not `true`. With it they lose the space as if each had been removed: their streams end, what they had open on its machines closes, and a person for whom it was the only space stays signed in with no space, like an account that has not joined one. The machines' links are closed and their keys are gone with their rows. The organization stays, with its administrators, also when this was its last space. Servers rented from a provider are not given back. The deletion's line (`tenant.purge`: who, the space's name and slug, the ids of its members, the counts) is kept in the organization's journal, and `space_purged` in the installation's sign-in journal. Content-addressed site blobs and files outside the database (uploads on disk or in object storage) are not removed by this call |
| `GET /api/spaces/{spaceId}/members` | member | | `{ members: { userId, email, name, role, joinedAt }[] }` |
| `GET /api/spaces/{spaceId}/apps` | member | | `{ apps: { id, name, version, targets, path? }[] }`: the apps installed for the space, from the store; `path` is the app's page at the hub (`/apps/space/{spaceId}/{appId}/`, a member's session; without one a GET leads to the sign-in), served with every machine off (docs/apps.md) |
| `PATCH /api/spaces/{spaceId}/members/{userId}` | owner | `{ role }` | `{ member }`; 409 `last_owner`. Every change of who is in a space or in what role (a space made, an invitation accepted, a role changed, a person removed or gone) is one transaction that also writes its line into the journal of changes (`member.add`, `member.role`, `member.remove`); two changes asked for at once are decided one after the other, so a space never loses its last owner |
| `DELETE /api/spaces/{spaceId}/members/{userId}` | owner, or self | | 204; 409 `last_owner`. In one transaction the person loses the membership, their roles on the space and its teams, their places in the teams, their lines in the access lists of its machines, the limits set for them there, their roles and requests in its documents, and the sessions they opened on its machines; the machines they own in the space, and those whose keys they hold, are revoked (to keep one, give it to another member first, `POST /api/machines/{machineId}/owner`, and have them accept it or register it again: [Whose keys](machine.md#whose-keys)) |
| `POST /api/spaces/{spaceId}/invites` | owner | `{ emails: string[], role?: "member" \| "owner", teamId?: string }` (≤ 20; `role` is what the invitee becomes, member by default; `teamId` is a team of this space the invitee joins on accepting, else 400 `invalid_request`; `GET /api/invites/{token}` then also says `teamName`) | 201 `{ invites: Invite[] }` |
| `POST /api/spaces/{spaceId}/invites/link` | owner | `{ maxUses?: number, days?: 1..7, teamId?: string }` | 201 `{ invite: Invite }`; returns the current active link invite if one exists and the body is empty (a link that names a team is always a new one) |
| `GET /api/spaces/{spaceId}/invites` | owner | | `{ invites: Invite[] }` (active ones; `url` absent: only hashes are kept) |
| `DELETE /api/spaces/{spaceId}/invites/{inviteId}` | owner | | 204 |
| `GET /api/invites/{token}` | anyone | | `{ spaceName, inviterName, kind, email: string \| null, valid: boolean }` (email masked `r***@company.ru`) |
| `POST /api/invites/{token}/accept` | signed in | `{}` | `{ space: SpaceRef }`; 403 `forbidden` (email mismatch), 410 `expired` |

```ts
type Invite = {
  id: string; kind: 'email' | 'link'; email: string | null; role: Role;
  url?: string;          // only in the answer that created it: `${publicUrl}/invite/${token}`
  sent?: boolean;        // email invites: false when there is no SMTP (the link is also in the hub log)
  maxUses: number | null; uses: number; expiresAt: string; createdAt: string;
};
```

**An instance administrator in a space they are not in.** An administrator of the installation (`HUB_ADMIN_EMAILS`)
passes the rights checks of every organization, tenant and team. When that role is what let them through, the hub
writes a line into the journal of the scope they reached: `operator.open` (an organization they have nothing in was
opened), `operator.view`, `operator.manage`, `operator.money` and the other checked actions (a tenant or a team), and
`operator.read` with `targetKind: "doc"` (a document of a space they are not a member of was opened). A line says who,
which scope and what, never the content; the same line is written once an hour however often it repeats. A member of
the space, or a person who manages it by a role of their own, leaves no such line. The request fails when the line
cannot be written.

### Space events (SSE)

`GET /api/spaces/{spaceId}/events` (member) — `text/event-stream`, a comment `: ping` every 20 s, no replay
(`Last-Event-ID` ignored): on (re)connect the UI refetches what it shows. Each event is `event: <type>` and one
`data:` line of JSON:

| `event` | `data` | Sent when |
| --- | --- | --- |
| `machine` | `{ machine: Machine }` | registered, online/offline, renamed, preflight or agents or proxy or policy changed, claimed |
| `machineRemoved` | `{ machineId }` | revoked |
| `job` | `{ machineId, job: Job }` | every step change of an install job (agent or SSH) |
| `login` | `{ machineId, login: Login }` | every state change of an agent login |
| `members` | `{}` | members or invites changed (refetch) |

Owners receive `job` and `login`; members receive `machine`, `machineRemoved`, `members`.

### Feature flags

Parts of the hub that are new ship dark: each is a flag, off until switched on for an organization. A flag is on for an
organization when, in this order: the instance forces it (`HUB_FEATURES_FORCE`: `name` on, `-name` off); else the
organization chose (the `org_features` table); else the instance defaults it on (the built-in `org.events` and
`machine.seats`, which need no service or secret, the [installation document](installation.md) over them, then `HUB_FEATURES_DEFAULT`); else it is off. A flag the document
locks is forced like one of `HUB_FEATURES_FORCE`, which wins over it. A choice made by this process is seen at once, one made by another replica within 5 seconds.

| Flag | Switches on |
| --- | --- |
| `ui.hx` | the new interface, and the background signal checker for the organization ([analytics.md](analytics.md#signals-требует-внимания)) |
| `ui.hx.live` | the lively hub: the common motion on every screen, free periods, sortable tables, the «Инструменты» screen |
| `org.events` | the organization's live stream, «Organization events» below |
| `env` | the machines' environment screen |
| `env.own` | a person's own layer of the environment: their own skills and MCP servers on their machines only, and their switches taking items off them ([environment.md](environment.md#own-layer)) |
| `catalog` | the catalog of tools and skills |
| `machine.resources` | editing a machine's resources and showing their price |
| `runtime.fleet` | one runtime for all of a person's machines, «Fleet» below |
| `chat.resume` | a chat of a machine that is off goes on on another machine of the same person from its snapshot in the hub's store ([resume.md](resume.md)); with `runtime.fleet` |
| `machine.seats` | the machines screen shows the machines of one server (one hostname within a tenant, a Linux user per person) as one server with the people's seats; the server's load, disk and hardware are shown once. Only the screen changes: the machines, their API and the actions on them stay as they are |
| `secrets.vault` | the hub's safe: the machines keep their secrets on the hub's Vault-compatible server ([../safe.md](../safe.md#the-hubs-safe)) |
| `efficiency` | the «Эффективность» figures: `GET /api/orgs/{org}/efficiency/summary` (merged requests per day from the code host, money per merged request from `usage_rollup_hour` at list prices, state of each source; the body also carries `metrics` in the shape of the screen's `IEffSummary`) the screen's overview, answered only to a person whose rollout switch `hub-efficiency` is on (`/api/admin/switches`, [rollout-switches.md](rollout-switches.md); otherwise 404 and the screen asks the gateway), `GET /api/orgs/{org}/efficiency/overview?scope=team|me&days=30` (IEffOverview: per day the spend and calls of `usage_rollup_hour`, the sessions and the shares from the sessions' `metrics`; a figure no machine measures is `null`; `scope=me` is the caller's own sessions), the markers (dated changes drawn over the charts: model, claude, plugins, memory, rule, eval; facts of the source `marker`, returned in the overview and stored from `HUB_EFFICIENCY_MARKERS` at every start), the personal tab, `GET /api/orgs/{org}/efficiency/me?days=30` (IEffMe: the wait for the person's reply and their newest sessions with spend, context and the share of re-read tokens above 250K) the person's own regression alerts, `GET /api/orgs/{org}/efficiency/regressions?state=all` (open ones by default; read only by the person they are addressed to, behind the same rollout switch), and the person's own weekly pulse, `GET`/`POST /api/orgs/{org}/efficiency/pulse` (`speed`, `quality`, `friction` 1..5, one row per person and week, read only by the author). The collector reads the merge request source (`HUB_MR_SOURCE_GITLAB_*`) hourly and runs when the instance turns the flag on for everyone (`HUB_FEATURES_DEFAULT=efficiency`) or forces it. Money per request divides by every request the host reports merged, not by those sessions mention |

| Method, path | Who | Request | Response |
| --- | --- | --- | --- |
| `GET /api/orgs/{org}/features` | a member of the organization | | 200 `FeaturesResponse`, every flag the hub knows in order |
| `PUT /api/orgs/{org}/features/{name}` | an instance administrator | `{ "enabled": true }` | 200 `{ feature: FeatureView }`; 404 for an unknown flag, 403 for anyone else; journal `org.feature` |

```json
{ "features": [
  { "name": "ui.hx", "enabled": true, "forced": false },
  { "name": "org.events", "enabled": true, "forced": true }
] }
```

`GET /api/orgs/{org}/capabilities` is the list behind the settings screen «Возможности»: every part of the hub that may be
on or off (the instance's settings, the organizations' flags above, the rollout switches of
[rollout-switches.md](rollout-switches.md)), each with a Russian name and description, its state, whether it is on by
default, what else it needs and why it is off by default. Only an administrator of the organization (or of the
installation) reads it; it changes nothing.

```json
{ "groups": ["Регулярные задачи и автоматизация"],
  "canChange": false,
  "capabilities": [
    { "id": "HUB_AUTOMATIONS", "group": "Регулярные задачи и автоматизация", "name": "…", "description": "…",
      "source": "env", "enabled": true, "defaultOn": true, "setBy": "HUB_AUTOMATIONS", "canToggle": false },
    { "id": "env", "source": "org", "enabled": false, "defaultOn": false, "why": "…", "canToggle": true }
  ] }
```

`source` says where it is decided: `env` (the instance's settings, shown and never changed here, `setBy` names the
variable), `org` (an organization's flag, changed with `PUT /api/orgs/{org}/features/{name}`) or `rollout` (a switch of
the installation, shown for everyone, changed with `PUT /api/admin/switches`). `canToggle` is true only for an
administrator of the installation (`canChange`) and for a flag the instance does not force.

`forced: true`: the instance decides (`HUB_FEATURES_FORCE`), the organization's choice changes nothing. The flags that
are on also come in the organization's view as `features: string[]` (`GET /api/orgs/{org}`), and the instance's own in
`GET /api/config` as `features`.

### Organization events (SSE)

`GET /api/orgs/{org}/events?scope=all|<tenant slug>` — `text/event-stream`, the live channel of the organization's
screens. It is gated by the `org.events` flag: with the flag off the answer is 404 `not_enabled`. `scope` is `all` (the
default) or the slug (or `tenant:<id>`) of one tenant; a scope that is none of them is 400 `invalid_request`, an outsider of the
organization 404, a person with no part in the tenant 403.

- Headers `Content-Type: text/event-stream`, `Cache-Control: no-cache, no-transform`, `X-Accel-Buffering: no`. The first
  lines are `retry: 3000` and a comment; an idle stream gets a comment `: heartbeat` every 25 seconds.
- Every event is `id: <n>`, `event: <kind>`, one `data:` line of JSON. Ids grow with every event of the process and start
  from the clock after a restart. The hub keeps the last 500 events of an organization: a reconnect with
  `Last-Event-ID` (or `?lastEventId=`) gets the events it missed that it may see; if the ring no longer holds them, or the
  id is from before a restart, it gets `event: resync` (`data: {}`) and the page refetches what it shows. A stream that
  does not keep up (64 events waiting) drops events and says `resync` as well. The stream never carries the only copy of
  anything: every resource an event announces has its GET.
- What a person sees depends on their role in the scope: an administrator everything, a lead what concerns their tenant
  and organization-wide events, a member only the events addressed to them. A tenant stream gets only that tenant's
  events. Streams end when the person leaves the organization or their role changes.

| `event` | `data` | Sent when, to whom |
| --- | --- | --- |
| `usage.tick` | `{ spendToday: Money, tokensToday, activeNow, chatsNow }` | every 10 seconds, and only while somebody listens to the scope; the organization's numbers to its administrators, a tenant's to its leads on the tenant stream only |
| `signal.new` | `{ signal: Signal }` | a signal was opened: to the leads of its tenant and administrators, and to the person it is addressed to |
| `limit.request` | `{ signalId, userId, name, scope: { kind, id } }` | a person asked for a higher limit: to those who may raise it |
| `members.changed` | `{ spaceId? }` | somebody joined or left a tenant or a team, or a role was given, taken or changed: to every member of the organization, on its stream and on the tenant's |
| `invites.changed` | `{ spaceId }` | an invitation was made, accepted or revoked: to the same streams |
| `resync` | `{}` | the stream lost events; refetch |

`spendToday` is the money the organization's accounts paid since midnight of its zone (`Money`, [analytics.md](analytics.md#money-and-periods)),
`tokensToday` the input, output and cache tokens of all funding, `activeNow` the people with a chat moved in the last 15
minutes, `chatsNow` those chats.

```
id: 1793660400000017
event: usage.tick
data: {"spendToday":{"usd":12.4,"shown":1115.2},"tokensToday":4210000,"activeNow":3,"chatsNow":4}

id: 1793660400000018
event: signal.new
data: {"signal":{"id":"g2offlineaaaaaaaaaaa","rule":"machine_offline","severity":"warn", …}}
```

The bus is behind an interface (`events.OrgBus`): the one in memory serves a single hub process; a replica set needs
one over a shared channel (for example PostgreSQL LISTEN/NOTIFY), which the rest of the hub does not notice.

### Fleet (flag `runtime.fleet`)

One page for all of a person's machines, across their organizations. With the flag off for every tenant of the person
these routes answer 404 `not_enabled` (the proxy: 404 `not_found`).

| Method, path | Who | Response |
| --- | --- | --- |
| `GET /api/me/machines` | signed in | `{machines: [{id, name, host, online, status, lastSeenAt, orgId, orgName, tenantId, tenant}]}`. With `?approval=1`, the optional `awaitingApproval` array lists only the viewer’s own machines waiting for trust as `{id, name}`. They remain outside `machines`. |
| `GET /api/v2/machines` | signed in | the same list as the runtime's `Machine[]` (`reach`, `lastSeenAt`, `orgName`, `tenant`) |
| `GET /api/v2/codex-resets` | signed in | the news of Codex resets: `{ on, announced?, last?, forecast?, source?, checkedAt?, failed? }` ([machines-resources.md](machines-resources.md#the-news-of-codex-resets)); the same for everybody |
| `GET /api/v2/machines/events` | signed in | `text/event-stream`: `event: fleet`, `data: {}` when the answer of `GET /api/v2/machines` may have changed for this person (a machine of a space they see was added, removed, renamed, switched on or off, or went on or off line; they joined or left a space, or their role changed). It carries nothing else: the page reads the list again. A comment line every 20 seconds keeps it open. The bus is one process's: with several replicas a page hears only the changes made on its own replica, and reads the list when its tab comes back into view |
| `ANY /api/v2/…?machine=<id>` | signed in | the runtime's own `/api/v2/…` on that machine through its agent tunnel; sockets too |
| `GET /api/v2/me`, `PATCH /api/v2/me/settings` | signed in | the hub's own, never sent to a machine, whatever `?machine=` says (also `/agents/api/v2/me…` and `/m/<id>/api/v2/me…`): the signed-in user's settings, kept by the hub per user with their own revision; `email` and `name` are the account's. A new account has the default settings at revision 1. Answers as a runtime's: `{r: accepted, me}`, `conflict` (409) on a stale `rev`, `bad-request` (400) on a patch that is not settings or a `defaultMachine` the user may not open. A main machine is a preference, not access: it is checked when saved, and every call to a machine is checked again |
| `GET /api/v2/{search,vault,push}` | signed in | no machine named: the person's first machine that is on answers |

A machine is listed and proxied by the one rule of `/m/<id>/…`: the person is in its tenant (or manages the organization),
the access list of the machine lets them in (`HUB_ACCESS_ENFORCE`), and in path mode the machine is trusted. Anything
else is not in the list and the proxy refuses it with 403/404. The answers are believed for 5 seconds, so a revoked
access takes effect within that time. The `machine` parameter is not passed on to the runtime.

#### The workspace at `/agents/` (flag `runtime.fleet`)

A hub built with the runtime's page (`make hub`, the image: tags `hubui webui`) serves it at `/agents/` on its own origin,
so a standalone hub gives one workspace for every machine of the fleet, the way a gateway does. The page loads from the
hub even when every machine is off; `GET /api/config` says `workspace: true`, and the hub page's «Рабочее пространство»
opens `/agents/` when the organization has the flag (otherwise the person's machine or the list of machines, as before).

| Path | Answer |
| --- | --- |
| `GET /agents/…` | the runtime's page: `<base href>` `/agents/`, `api-base` `/agents`, the home machine's `platform-api` and settings (`hl-config`, believed for a minute) with `hubUrl`/`hubLink` of this hub; `assets/` immutable, the rest `no-cache`; a path with no file is the page (deep links), a missing file 404 |
| `ANY /agents/api/v2/…` | the Fleet routes above, with the workspace's rule for machines (below) |
| `ANY /agents/api/…?machine=<id>` | the runtime's own `/agents/api/…` on that machine (Sinopia, the platform API, files, sockets); no `machine` or `machine=local`: the home machine, the person's first machine that is on |
| `POST /agents/api/auth/logout` | signs out of the hub |

Not signed in: a page asks for `/signin?next=…`, an API call is 401; a request from another site is 403 `cross_site`.
No machine of the person's: 404. The design access routes (`/api/<platform>/design/access…`) are answered by the hub,
as on `/m/<id>/`.

What a machine answers in the workspace runs on the hub's origin, so in either mode only a machine the hub trusts is in
it (made by an instance admin, or trusted with `HUB_MACHINE_TRUST`); any other is not listed and is refused with 403
`machine_untrusted`. In subdomain mode `/api/v2/machines` still lists it: there it opens on an origin of its own. The
preview slots of a machine (`/m/<id>/__pv/…`) are the path mode's: in subdomain mode a preview opens on the machine's
origin. With `HUB_PREVIEW_SLOT_DOMAIN` and the `preview-slot-host` switch a slot also opens on an origin of its own,
`POST /api/preview/slot-open {machine, path}` (member; answers `{url, host}`): [preview-slots.md](preview-slots.md).

#### Moving a chat between machines (flag `runtime.fleet`)

The runtime's chat move (`/api/v2/move/*`, one machine's chat to another) driven by the hub, so the two machines need no
shared secret: the hub makes a one-time key for the operation, hands it to both ends, and never sees the bundle. The
person must be let into both machines by the rule above; a machine that is away or not theirs is refused before
anything is asked of the source. Flag off: 404 `not_enabled`.

| Method, path | Response |
| --- | --- |
| `GET /api/v2/chat-move/status?machine=&conv=` | `{enabled, moved: {toMachine, toName, toConv, at} \| null}`: where a chat went, as the old machine remembers it |
| `GET /api/v2/chat-move/targets?machine=&conv=` | `{source: {ok, code?, project, dirty, busy}, targets: [{machineId, name, orgName, online, ok, code?, checks, filesOk, agents}]}` |
| `POST /api/v2/chat-move` | body `{opId, machineId, convId, targetMachineId, provider, profile?, model: {id, effort?}, withoutFiles}`; `{targetMachineId, targetName, convId}` |

A refusal is `{error, code}` with the words for the person: 409 `machine_offline`, 403 `no_access`, 400 `same_machine`,
409 `move_running` for a repeat of an `opId` that still runs, and the runtime's own (`changed`, `commit_missing`, …).
If the old machine refuses to be sealed after the import, or the import's answer is lost, the import is discarded and
the chat stays where it was. If the old machine does not answer the seal, the hub asks it again a few times, and then
answers 502 `seal_unknown` and keeps the import: the old machine may be sealed already, and then the new chat is the only
one that goes on.

With `chat.resume` on for both machines' organizations, a move from a machine that is off between two machines the
person made goes on from the chat's snapshot instead of answering `machine_offline`: the hub asks only the target, the
answer adds `fromSnapshot: true`, and the source is not sealed ([resume.md](resume.md)). The web asks for the choices
first: with the source off and the flag on for its organization (machine made by the person), `status` answers
`{enabled: true, moved: null, offline: true}` and `targets` answers `source: {ok: true, project: false, dirty: false,
busy: false, offline: true, fromSnapshot: true}` with only the person's own machines that are up; without the flag or
for someone else's machine `targets` answers 409 `machine_offline` / 404 as before.

### Workspace access and administrative notifications

These signed-in routes live on the hub at `/api/me/…`. They work without a running machine.
Send JSON on the same origin. Responses use `Cache-Control: no-store`.

| Request | Result |
| --- | --- |
| `GET /api/me/workspace-access` | `{state, machines: [{id, name, state, requestedAt?, retryAt?}], workspaceExtension?}`. Only the person's own active machines waiting for review in a fleet-enabled space appear here. The optional public UI manifest is the same one as in the workspace page. |
| `POST /api/me/workspace-access` with `{machineId}` | Request review or remind the same recipients. Returns the updated status. A reminder replaces the request after 15 minutes. Earlier repeats return 429 with `Retry-After`. A machine outside the person's scope returns 404, a trusted one 409. |
| `GET /api/me/admin-notifications` | `{enabled, unread, items: [{id, type, at, read, …}]}`. The newest item comes first. Scope, requester, machine and action fields are included only where applicable. `canOpenMachine` allows a link to the administrative card. `canTrust` allows offering the guarded trust action. |
| `POST /api/me/admin-notifications/read` with `{ids, read}` | Returns the updated feed. Accepts 1–500 currently visible item IDs. An unknown, stale or inaccessible ID returns 404 for the whole batch. Read markers belong to one person. Reading leaves the underlying request or signal open. |

`ready` means at least one of the person's machines may answer on the workspace origin. `no_machine`
means there is no eligible machine of their own. `needs_trust` requests go to everyone who may manage
the tenant under the machine trust guard. `blocked` requests go only to installation administrators,
including when a runtime subdomain can open a machine but the workspace origin cannot. An administrator
outside that tenant receives the requester's contact without a machine identifier or name.
The only approval action remains `POST /api/machines/{machineId}/trust`.

The feed recomputes permissions on reads and changes. It includes pending reviews, machine diagnostics,
recent failed operations and access changes, open environment proposals and active administrative
signals in the viewer's scopes. Personal alerts and chat notices stay out. A new reminder gets a fresh
item ID and becomes unread. Trust, reassignment, re-registration, a move or revocation clears a request.

### Machines

| Method, path | Who | Request | Response |
| --- | --- | --- | --- |
| `GET /api/spaces/{spaceId}/machines` | member | | `{ machines: Machine[] }` |
| `POST /api/spaces/{spaceId}/machines/codes` | member (a member who does not manage the space: the machine is their own and waits for trust; three codes per 30 min) | `{ profile: Profile, confirmFull?: boolean }` | 201 `{ code, expiresAt, profile, command }`; 400 when `profile=full` without `confirmFull: true`; 422 `provider_off` for `container` without `HUB_CONTAINER_IMAGE` |
| `POST /api/spaces/{spaceId}/machines/local` | owner who is instance admin | `{}` | 200 `{ machine: Machine }`; 404 when no unclaimed local machine; 403 not admin |
| `GET /api/spaces/{spaceId}/machines/ssh` | owner | | 200 `{ publicKey }` — `ssh-ed25519 AAAA… harnessly`, **this space's own** key (made on first use, one per space, the private half sealed in the database); only the space's owners see it; 422 `provider_off` when `HUB_SSH=off` |
| `POST /api/spaces/{spaceId}/machines/ssh` | owner | `{ host, port?: 22, user, profile: Profile, confirmFull?: boolean, hostKeyFingerprint?: 'SHA256:<43 base64 chars>' }` | 202 `{ jobId }`; progress as `job` events, kind `ssh-install`. Without `hostKeyFingerprint` the job only shakes hands and fails with `host_key_unconfirmed` carrying the server's fingerprint; send the request again with it (400 `invalid_request`, `details.field` = `hostKeyFingerprint`, when malformed). Non-public addresses fail with `ssh_blocked` |
| `GET /api/machines/{machineId}` | member with inventory access | | `{ machine: Machine, setup, canTrust }` |
| `PATCH /api/machines/{machineId}` | owner | `{ name }` | `{ machine: Machine }` |
| `DELETE /api/machines/{machineId}` | owner | | 204 (revoked, link closed with 4010) |
| `GET /api/machines/{machineId}/open` | member | `?redirect=1` answers 302 instead | `{ url }` — path mode: `/m/<id>/` (403 `machine_untrusted` unless an instance administrator connected the machine or, with `HUB_MACHINE_TRUST=on`, the owner of its space trusted it); subdomain mode: `https://<id>.<HUB_RUNTIME_DOMAIN>/m/<id>/?hl_ticket=<t>` (60 s, single use) |
| `POST /api/machines/{machineId}/trust` | owner | `{}` | `{ machine: Machine }` — path mode only, and only with `HUB_MACHINE_TRUST=on`: the owner of the machine's space lets the hub open it on its own origin (journal `machine_trusted`). `DELETE` takes the trust back (`machine_untrusted`). 409 `trust_unavailable` in subdomain mode (every machine has its own origin there) or with `HUB_MACHINE_TRUST` off. `Machine.runtime` is `ready`, `needs_trust` (the owner may trust it) or `blocked` (path mode with trust off: only administrator-connected machines open) |
| `POST /api/machines/{machineId}/accept` | the machine's owner, signed in | `{}` | `{ machine: Machine }` — the owner accepts the keys a machine handed to them holds: their own data reaches it from now on ([Whose keys](machine.md#whose-keys); journal `machine_keys_accepted`). 403 `forbidden` for anybody else, a space owner included; 409 `owner_changed` |
| `POST /api/machines/{machineId}/preflight` | owner | `{}` | `{ preflight: PreflightReport }` (runs it again) |

Resources, load and operations of a machine (only with the organization's `machine.resources` feature, 404 `not_enabled`
otherwise; [machines-resources.md](machines-resources.md)):

| Method, path | Who | Request | Response |
| --- | --- | --- | --- |
| `GET /api/machines/{machineId}/resources` | view of the tenant | | `ResourcesResponse` — size, price, plans, hardware, console link, active operations; 200 with `provider.supported: false` without a provider |
| `POST /api/machines/{machineId}/resources/quote` | manage | `{ cpu, ramGB, diskGB }` | `{ machineId, want, price, current, delta }` |
| `POST /api/machines/{machineId}/resize` | manage | `{ cpu, ramGB, diskGB }` | 202 `{ op }`; 409 `not_managed`, `current_unknown`, `no_change`, `op_busy`; 422 `not_supported`, `disk_shrink` |
| `GET /api/machines/{machineId}/ops` | view | `?active=1` | `{ machineId, ops: Op[] }` — the last 50 |
| `POST /api/machines/{machineId}/ops/{opId}/cancel` | manage | | `{ op }`; 409 `not_cancellable`, `op_finished` |
| `GET /api/machines/{machineId}/metrics` | view | `?range=1h\|6h\|24h\|7d` | `MetricsResponse` — five-minute buckets of CPU, memory, disk and chats |
| `PUT /api/machines/{machineId}/managed` | manage | `{ capability: 'budget'\|'env'\|'resources'\|'access', managed }` | `{ machineId, managed: { budget, env, resources, access } }` |
| `POST /api/machines/{machineId}/restart` | manage | `{ what: 'runner'\|'machine'\|'vm', when?: 'now'\|'drain'\|'after_chats' }` | 202 `{ jobId, op }` (see [analytics.md](analytics.md#machines)) |

With `HUB_ACCESS_ENFORCE=on`, `GET /api/machines/{machineId}/open` and every request through the proxy answer 403
`machine_access` to a member who is not on the machine's access list.

`command` is exactly `curl -fsSL <publicUrl>/install | sh -s -- --token <code> --profile <profile>`, with `sudo sh` in place
of `sh` for the `dir` profile (it needs root); the UI shows and copies it as is.

### Agents on a machine (owner only)

All of these relay one agent operation and answer 502/504 per [errors](#errors) when the machine is away or fails.

| Method, path | Request | Response | Agent op |
| --- | --- | --- | --- |
| `GET /api/machines/{id}/agents?refresh=1` | | `{ agents: AgentStatus[], clis: CLIStatus[] }` (cached without `refresh`; `clis` are the machine's [other CLIs](machine.md#cli-sign-in)) | `agents.status` |
| `POST /api/machines/{id}/agents/{provider}/install` | `{ from?: 'provider' }` | 202 `{ jobId }` | `agents.install` |
| `POST /api/machines/{id}/agents/{provider}/check` | `{ proxyUrl?: string }` (check through this proxy without saving it) | `{ check: ProviderCheck }` (timeout 30 s) | `provider.check` |
| `POST /api/machines/{id}/agents/{provider}/login` | `{ method: 'link' \| 'console' }` | 202 `{ login: Login }` (state `starting`); 409 `conflict` (`login_running`). `{provider}` may be the id of a CLI the machine reported, with `console` only (400 otherwise); an id it did not report is 404 | `login.start` |
| `POST /api/machines/{id}/logins/{loginId}/code` | `{ code }` | 204 | `login.code` |
| `DELETE /api/machines/{id}/logins/{loginId}` | | 204 | `login.cancel` |
| `POST /api/machines/{id}/agents/{provider}/key` | `{ envelope: Envelope }` | `{ check: KeyCheck }` | `key.deliver` |
| `POST /api/machines/{id}/agents/{provider}/key/verify` | `{}` | `{ check: KeyCheck }` | `key.verify` |
| `GET /api/machines/{id}/proxy` | | `{ proxy: ProxySummary }` | `proxy.get` |
| `PUT /api/machines/{id}/proxy` | `{ scope: 'all' \| 'claude' \| 'codex', url }` | `{ proxy: ProxySummary }` | `proxy.set` |
| `DELETE /api/machines/{id}/proxy?scope=all\|claude\|codex` | | `{ proxy: ProxySummary }` | `proxy.clear` |
| `POST /api/machines/{id}/env` | `{ name, envelope: Envelope }` | `{ env: string[] }` | `env.deliver` |
| `DELETE /api/machines/{id}/env/{name}` | | `{ env: string[] }` | `env.remove` |
| `POST /api/machines/{id}/gitkey` | `{}` | `{ publicKey }` | `gitkey.ensure` |

`provider=gemini` answers 422 `provider_off` everywhere. The «Сохранить и проверить» button of the proxy form is
`PUT …/proxy` then `POST …/agents/{provider}/check`; after an `ok` the UI starts the install again with
`from: 'provider'`.

The hub never logs request bodies of `…/key`, `…/env`, `…/proxy`, `…/logins/*/code`, nor stores them.

### Runtime proxy

| Path | What |
| --- | --- |
| `/m/{machineId}/*` (path mode, on the hub origin) | needs the hub session and membership, and a machine an instance administrator connected (else 403 `machine_untrusted`); otherwise 302 to `/signin?next=…` |
| `GET /design-invites/{token}` | a navigation only: no session sends the person to `/signin?next=…`, a signed-in person is handed to the design access API, which consumes the invite ([design-access.md](design-access.md)) |
| `GET /api/site-entry` | where a visitor of a team-only site is sent to prove who they are: the hub checks the person is signed in and a member of the site's space, then sends them back to the site with a one-time ticket ([sites.md](sites.md)); present only when sites are on |
| `GET /api/admin/network`, `PUT /api/admin/network` | an administrator of the installation: read and replace the network policy served at `/dl/network.json`; a policy that is not valid is refused |
| `https://{machineId}.{HUB_RUNTIME_DOMAIN}/m/{machineId}/*` (subdomain mode) | needs the `__Host-hl_run` cookie of that host (`hl_run` without https); `?hl_ticket=` trades a ticket for it (then 302 without the ticket); without either, 302 to `<publicUrl>/api/machines/<id>/open?redirect=1` |

Everything below the base path goes to the runtime unchanged (HTTP and WebSocket). The hub answers itself only:
`POST /m/{id}/api/auth/logout` → 204 (the runtime page's sign-out is the hub's), and when the machine is offline an
HTML page «Машина не на связи» with status 502.

### Machine endpoints (no cookie)

| Method, path | Request | Response |
| --- | --- | --- |
| `GET /install` | | `text/x-shellscript`: `deploy/install/install.sh` (from `HUB_DIST_DIR`) with `HARNESSLY_HUB_URL` set to the public URL and, when `HUB_CONTAINER_IMAGE` is set, `HARNESSLY_IMAGE` set to it, on the lines right after the shebang |
| `GET /dl/manifest.json` | | `{ version, files: { "<name>": { sha256, size } } }`, names `runtime-<os>-<arch>`, `agent-<os>-<arch>` for linux/darwin × amd64/arm64 |
| `GET /dl/web.json`, `GET /dl/web.tar.gz` | | the machines' page released apart from the runtime: its version, SHA-256 and the archive of `web/dist`, taken from the protected package `web/<version>` and verified (`internal/hub/webpkg`); 404 without `HUB_WEB_PACKAGE_URL` |
| `GET /dl/release.json`, `GET /dl/release.json.sig` | | the signed release manifest and its signature, served when `HUB_DIST_DIR` holds them (the release makes and signs them, never the hub) |
| `GET /dl/network.json` | | the deployment's network policy (internal hosts, the company's roots, the proxy) that machines take on their own; 404 when the folder has no `network.json` (a hub of the open internet has none) |
| `GET /dl/obsidian/{file}` | | the Obsidian plugin's three files and `harnessly-obsidian.zip` (the files in a `harnessly/` folder for `<vault>/.obsidian/plugins`); the plugin reads them to update itself |
| `GET /dl/{name}` | | the binary (`application/octet-stream`), from `HUB_DIST_DIR` |
| `POST /agent/register` | `RegisterRequest` | 201 `RegisterResponse` (200 when the machine kept its id, below); 410 `expired`, 400, 429 |
| `GET /agent/v1` | WebSocket upgrade with the signed `Authorization` header | 101; 401 bad signature/unknown key/old time/replayed nonce; 403 revoked (`forbidden` with `details.reason: "revoked"`; only this, or the close code 4010, stops the agent dialing: a 403 without it, as a proxy may answer, is retried with the usual backoff); 426 agent older than `HUB_MIN_AGENT_VERSION` |
| `POST /agent/settings` | signed over the body, under `harnessly-agent-settings-v1` | the settings of harnessly a person has on all their machines, [settings-sync.md](settings-sync.md): `{for, set: [{key, value, at}]}` → `{person, account, handed, since, settings}`; 409 `person_changed`, 403 `settings_no_owner` |
| `POST /agent/peers/send`, `POST /agent/peers/directory` | signed like the dial, under `harnessly-agent-peers-v1` | messages between machines, [peers.md](peers.md); 404 unless `HUB_PEERS=on` |
| `GET /agent/jobs/builders`, `GET\|POST /agent/jobs`, `GET /agent/jobs/{id}`, `POST …/cancel`, `POST …/finish`, `PUT\|GET …/input`, `PUT\|GET …/out?path=` | signed like the dial, under `harnessly-agent-jobs-v1` | the pool of builders and the heavy jobs, [builders.md](builders.md); 404 with `HUB_BUILDERS=off` |
| `DELETE /agent/v1` | the machine removes itself: an `Authorization` header made like the dial's, signed under the domain `harnessly-agent-unlink-v1` (a dial's signature does not do) | 204 (revoked as `DELETE /api/machines/{id}` does: link closed with 4010, `machineRemoved` event); 401 bad signature/unknown key/old time/replayed nonce; 403 already revoked |

```ts
type RegisterRequest = {
  code: string;                 // hx_…
  publicKey: string;            // Ed25519, base64 std, 32 bytes
  encKey: string;               // X25519, base64 std, 32 bytes
  hostname: string; os: 'linux' | 'darwin'; arch: 'amd64' | 'arm64'; unixUser: string;
  profile: Profile; via: 'command' | 'ssh' | 'local' | 'container';
  agentVersion: string;
  // A machine that registers again over a registration it holds: its id there, and an Ed25519 signature (base64 std)
  // by that registration's key of "harnessly/reregister/v1\n<machineId>\n<hex sha256 of code>\n<publicKey>". When the
  // machine is in the code's space, is neither removed nor switched off, and the signature is by the key the hub
  // holds for it, the machine keeps its id, name and place and gets the new keys (200, its open link is closed).
  // Anything else registers a new machine (201), as without the claim.
  previous?: { machineId: string; proof: string };
};
type RegisterResponse = {
  machineId: string;
  dialUrl: string;              // wss://<host>/agent/v1 (ws:// when the public URL is http)
  runtimeBasePath: string;      // /m/<machineId>
  hubUrl: string;               // public URL
  spaceName: string | null;     // null for the local machine before it is claimed
};
```

The code's profile wins over the request's when they differ (the hub records the code's). A local code
(`HUB_LOCAL_CODE_FILE`) registers with `spaceId = null`, `via = local`, and is renewed by the hub when used or
expired, so the local machine can re-register after its volume was wiped.

## Agent link, protocol 2

### Dial and signature

The agent dials `dialUrl` from `machine.json` with these headers:

```
Authorization: Harnessly-Ed25519 m=<machineId>, t=<unix seconds>, n=<nonce>, s=<signature>
X-Harnessly-Protocol: 2
X-Harnessly-Agent-Version: <version>
```

`nonce` is 16 random bytes, base64url without padding. `signature` is Ed25519 over the bytes of the five lines below
joined by `\n` (no trailing newline), base64url without padding:

```
harnessly-agent-dial-v1
<machineId>
<t>
<nonce>
<host>
```

`host` is the host (and `:port` if not default) of the dial URL, lower-case, as the agent dialed it; the hub compares
with its public URL's host. The hub accepts `|now - t| ≤ 120 s`, a nonce not seen in the last 5 minutes for that
machine, a key that matches the machine and no `revoked_at`.

Both sides use `internal/hubproto` (owned by AGENT): `DialMessage(machineID, t, nonce, host) []byte`,
`SignDial(priv, …) (header string)`, `ParseDialHeader(string) (DialAuth, error)`, `VerifyDial(pub, DialAuth, host, now)`.

Close codes from the hub: `4003` switched off (existing; agent waits a minute), `4010` revoked (agent stops dialing
until restart and logs `machine revoked by the hub`), `4011` replaced by a newer link of the same machine (agent
redials normally), `4012` protocol too old (agent waits an hour).

### Frames

Unchanged from v1: a request `{"op": "...", "id": <number|string>, ...params}` gets exactly one
`{"id": …, "ok": true, "result": …}` or `{"id": …, "ok": false, "error": "<code>: <text>"}`; events are
`{"event": "...", ...}`; tunnel bytes are binary frames (kind byte, 16-byte tunnel id, payload).

Protocol 2 error strings start with a code and a colon. Codes and the hub's HTTP mapping:

| Agent code | Meaning | Hub answers |
| --- | --- | --- |
| `policy_denied` | the local policy switched the operation off | 403 `machine_policy` |
| `unsupported` | unknown op or provider (gemini) | 422 `provider_off` |
| `busy` | a login or install for that provider is already running | 409 `conflict` |
| `not_found` | unknown `loginId`/`jobId`/name | 404 |
| `invalid` | bad parameter (envelope does not open, bad env name, bad proxy URL) | 400 `invalid_request` |
| `failed` | the operation ran and failed (text says why) | 502 `machine_error` |

### Operations (hub → agent)

| `op` | Params | `result` |
| --- | --- | --- |
| `hello` | `{ docs?: { reader: string, oldHosts?: string[] } }` — the hub's documents: where they are read (`https://<hub>/agents/docs/`, `""` for a hub that keeps none) and the hosts of their old address; absent from an older hub | `Hello` |
| `link.subscribe` | `{ events: string[] }` | `{}` — this link gets only these events from now on; a link that never sent it gets all (v1 behaviour). The hub sends `["job","login","agents","preflight","policy"]` |
| `preflight.run` | | `PreflightReport` (≤ 20 s) |
| `agents.status` | `{ providers?: Provider[] }` | `{ agents: AgentStatus[] }` (claude and codex, probed in parallel, ≤ 25 s each; the hub waits 35 s) |
| `agents.install` | `{ jobId, provider, from?: 'provider' }` | `{ jobId }` at once; then `job` events until `state` is `done` or `failed` |
| `provider.check` | `{ provider, proxyUrl?: string }` | `ProviderCheck` (≤ 25 s) |
| `proxy.get` | | `ProxySummary` |
| `proxy.set` | `{ scope: 'all' \| 'claude' \| 'codex', url }` | `ProxySummary` |
| `proxy.clear` | `{ scope }` | `ProxySummary` |
| `login.start` | `{ loginId, provider, method: 'link' \| 'console' }` | `Login` (state `starting`); then `login` events |
| `login.code` | `{ loginId, code }` | `{}` — Claude link login only |
| `login.cancel` | `{ loginId }` | `{}` |
| `key.deliver` | `{ provider, envelope: Envelope }` | `KeyCheck` (after saving) |
| `key.verify` | `{ provider }` | `KeyCheck` |
| `env.deliver` | `{ name, envelope: Envelope }` | `{ env: string[] }` |
| `env.remove` | `{ name }` | `{ env: string[] }` |
| `gitkey.ensure` | | `{ publicKey }` — `ssh-ed25519 … harnessly@<hostname>`; made once at `~/.ssh/harnessly_ed25519`, with a `Host *` `IdentityFile` entry added to `~/.ssh/config` |
| `runtime.session` | `{ subject, name? }` (subject = the person's email) | `{ cookieName, token, expiresAt }` — a page session signed with the pair secret, 12 h |
| `usage.read` | `{ epoch, after, max }` | `{ epoch, records, last, more }` — facts of spend, [usage.md](usage.md); only when `hello.features` has `usage` |
| `usage.ack` | `{ epoch, seq }` | `{}` — [usage.md](usage.md) |
| `budget.set` | `{ version, mode, issuedAt, entries }` | `{ version }` — the limits the machine applies, [limits.md](limits.md#on-the-machine); only when `hello.features` has `budget` |
| `env.set` | `{ rev, hash, items: EnvItem[], installation? }` (`installation`: what the [installation document](installation.md) says for machines, only to an agent with `environment.installation`; its `checks` carry scripts and go only to one with `environment.installation.checks`) | `EnvState` `{ rev, hash, applied: { itemId, status: 'ok' \| 'error' \| 'pending', message? }[] }` — the machine's whole environment list, [environment.md](environment.md#machines); only when `hello.features` has `environment`. A wrong `hash` is refused |
| `peers.deliver` | `{ sender, message }` | `PeerResult` — a message from an agent of another machine for a chat of this one, [peers.md](peers.md); `policy_denied` with the policy's `peers` off |
| `peers.directory` | `{ sender }` | `{ chats }` — the chats of this machine that sender may write to, [peers.md](peers.md) |
| `job.caps` | `{}` | `{ caps, slots, tools }` — what this machine can run as a builder, [builders.md](builders.md); `policy_denied` without `AGENT_HUB_JOBS=on` |
| `job.start` | `{ jobId, argv, env?, timeoutSec, input, outputs }` | `{}` — runs a heavy job in a folder of its own; `busy` with no free slot, `policy_denied` for a tool not in the machine's list |
| `job.poll` | `{ jobIds }` (at most 50) | `{ jobs: { id: { status, exitCode?, error?, log?, outputs? } } }`; a job the agent does not know is missing |
| `job.cancel` | `{ jobId }` | `{}` — kills the job's process group |
| `tunnel.open` | v1, unchanged; target `runtime` only for the hub (passes the policy's route filter) | v1 |

The v1 operations (`transcripts.*`, `state.*`, `conversations.start`, `docs.*`, `design.*`, `eval.*`, `status.send`)
stay for the closed cluster. The hub does not call them; on a hub link they answer `policy_denied`.

### Events (agent → hub)

| `event` | Fields | When |
| --- | --- | --- |
| `job` | `{ job: Job }` | each step change of an install |
| `login` | `{ login: Login }` | each state change of a login |
| `agents` | `{ agents: AgentStatus[] }` | after an install, login, key change, and when a periodic check (every 5 min) differs |
| `preflight` | `{ report: PreflightReport }` | after connect and every 30 min |
| `usage.available` | `{ epoch, seq }` | new spend facts in the outbox ([usage.md](usage.md)), at most every 10 s, and after connect |
| `policy` | `{ policy: Policy }` | the policy file or the kill switch changed (the kill switch then closes the link) |
| `env.state` | `{ state: EnvState }` | the outcome of applying the environment list changed without a new `env.set` ([environment.md](environment.md#machines)) |

### Types

```ts
type Hello = {
  protocol: 2;
  agentVersion: string; user: string; home: string; hostname: string;
  features: string[];          // v1 list plus: "preflight","agents","login","provider-check","proxy","keys","env","gitkey","runtime-session", and "tunnel" when the agent has a runtime port
  machineId: string;
  os: 'linux' | 'darwin'; arch: 'amd64' | 'arm64';
  profile: Profile;
  policy: Policy;
  budgetVersion?: number;      // with "budget": the version of the limits list the machine holds (limits.md)
};

type Policy = {
  terminal: boolean;           // runtime terminal socket and shell tabs reachable through the tunnel: /api/terminal, /api/v2/terminal, /api/v2/conversations/<id>/terminals…, and the login console (/console/…, /api/console/…); also, with it off, the chat types only into a running agent, refuses `!` (shell mode) lines and does not approve tool calls
  agentLogin: boolean;
  keys: boolean;               // key.deliver
  env: boolean;                // env.deliver, gitkey.ensure
  install: boolean;            // agents.install
  runtimeSession: boolean;     // runtime.session and tunnel.open (off = nobody opens the runtime through the hub)
  peers: boolean;              // peers.deliver, peers.directory: messages from agents of other machines (peers.md)
  denyRoutes: string[];        // runtime path prefixes after the base path, e.g. ["/api/terminal"]
  source: string;              // the file it was read from, or "default"
};

type Check = { id: string; level: 'ok' | 'warn' | 'fail'; message: string };

type PreflightReport = {
  at: number;
  osName: string;              // "Ubuntu 24.04", "macOS 15.1" (from /etc/os-release PRETTY_NAME or sw_vers)
  os: 'linux' | 'darwin'; arch: 'amd64' | 'arm64';
  cpus: number;
  memTotal: number; memAvailable: number;
  disk: { path: string; total: number; free: number };  // the work folder's filesystem
  tools: {
    tmux: { installed: boolean; version: string | null; compatible: boolean };
    git: { installed: boolean; version: string | null };
    node: { installed: boolean; version: string | null };   // Codex needs ≥ 20
    claude: { installed: boolean; version: string | null };
    codex: { installed: boolean; version: string | null };
  };
  checks: Check[];
};
```

`checks` ids and levels: `disk` (free < 3 GB fail, < 10 GB warn), `memory` (total < 2 GB fail, available < 1 GB warn),
`tmux` (missing or < 2.9 fail), `git` (missing warn), `node` (missing or < 20 warn: "Codex не поставить без Node.js
20+"), `clock` (off by more than 60 s against the hub's `Date` header, warn). The UI line «на связи · Ubuntu 22.04 ·
32 ядра · 64 ГБ памяти · 412 ГБ свободно» is built from `osName`, `cpus`, `memTotal`, `disk.free`.

```ts
type AgentStatus = {
  provider: Provider;
  soon?: true;                 // gemini only (added by the hub; the agent never reports gemini)
  installed: boolean;
  version: string | null;
  login: 'logged_in' | 'logged_out' | 'unknown';
  authMode: 'subscription' | 'api_key' | 'cloud' | null;
  overriddenBy: string | null; // e.g. "ANTHROPIC_API_KEY": a key in the environment beats the subscription login
  access: ProviderCheck | null;// last provider check, if any
};
```

Status comes from `claude auth status` (JSON, exit code) and `codex login status` (exit code; mode from its text), run
through the account's login shell with the agent env files sourced.

```ts
type ProviderCheck = {
  provider: Provider;
  verdict: 'ok' | 'network' | 'rejected';
  at: number;
  via: 'direct' | 'proxy';
  host: string;                // the host the verdict is about: the first that failed, else the API host
  status: number | null;       // HTTP status when the server answered
  detail: string | null;       // network: the error ("timeout", "connection refused", "certificate …"); rejected: first 300 chars of the body
  hosts: { host: string; dns: boolean; tcp: boolean; tls: boolean; ms: number; error: string | null }[];
};
```

Hosts: Claude — `api.anthropic.com`, `claude.ai`, `platform.claude.com`; Codex — `api.openai.com`, `chatgpt.com`,
`auth.openai.com`. The light request is `GET https://api.anthropic.com/v1/models` / `GET https://api.openai.com/v1/models`
without a key: a 401 with the provider's JSON error is `ok` (reachable and answering); any other non-2xx is
`rejected`; no answer is `network`. 8 s per host.

```ts
type ProxySummary = {
  all: ProxyEntry | null; claude: ProxyEntry | null; codex: ProxyEntry | null;
};
type ProxyEntry = {
  scheme: 'http' | 'https' | 'socks5';
  host: string;                // host:port, never credentials
  bridge: string | null;       // "127.0.0.1:<port>" when a SOCKS bridge runs
};
```

Proxy URLs accepted: `http://`, `https://`, `socks5://`, `socks5h://`, optional `user:pass@`. The effective proxy of an
agent is its own scope, else `all`.

```ts
type Job = {
  id: string;
  kind: 'agent-install' | 'ssh-install';
  provider: Provider | null;
  state: 'running' | 'done' | 'failed';
  steps: { id: string; state: 'wait' | 'run' | 'ok' | 'fail'; detail: string | null }[];
  error: { code: string; message: string } | null;
  check: ProviderCheck | null; // set when the provider step failed
};
```

Step ids, in order (the UI owns the labels, copied from the mockup):

| kind | step ids | UI labels |
| --- | --- | --- |
| `agent-install` | `system`, `provider`, `download`, `install`, `verify` | «Проверяем систему», «Проверяем, что серверы {vendor} отвечают», «Скачиваем {name}», «Ставим на {machine}», «Проверяем запуск» |
| `ssh-install` | `ssh`, `preflight`, `install`, `online` | «Связь по SSH», «Проверяем диск и память», «Ставим агента harnessly», «Машина на связи» |

`ssh-install` jobs are the hub's own (it emits them on the SSE stream); `detail` of the `ssh` step carries the host
key fingerprint `SHA256:…`. `from: 'provider'` starts an install at the provider step (the earlier ones are `ok`).

Error codes of the `ssh` step: `host_key_unconfirmed` (the request carried no `hostKeyFingerprint`: nothing was run and
no key was offered; the `ssh` step `detail` and the message carry the server's key type and fingerprint to show the owner,
who compares it with the server's own and repeats the request with it), `host_key_mismatch` (the server showed another key
than the confirmed one; nothing was run), `ssh_blocked` (the address is not on the public internet: private, loopback,
link-local, shared, documentation and reserved ranges, and IPv6 forms that carry such an IPv4 address; `HUB_SSH_ALLOW_PRIVATE=on`
lets a self-hosted hub through, the cloud edition never), `ssh_unreachable` (refused, timed out, unknown name or no SSH:
one message on purpose), `ssh_auth` (the server did not take the space's key). The name is resolved once, every answer
must be public, and the connection goes to the address that was checked.

```ts
type Login = {
  id: string;
  provider: Provider;
  method: 'link' | 'console';
  state: 'starting' | 'url' | 'waiting' | 'verifying' | 'done' | 'failed' | 'expired' | 'cancelled';
  url: string | null;          // link: the provider page to open
  userCode: string | null;     // Codex device code to enter on that page ("K7QF-2M9P")
  needsCode: boolean;          // Claude: the UI shows «вставьте код» and posts it with login.code
  consoleUrl: string | null;   // console: a console page of the runtime under its base path, e.g. "/m/<id>/console/<hex16>"
  expiresAt: number | null;    // Claude 10 min, Codex 15 min from start
  error: string | null;        // failed: human text; e.g. link not found on screen in 10 s → "Не нашли ссылку входа, войдите в консоли"
  status: AgentStatus | null;  // on done
};
```

A console is a text page the runtime serves (`POST <base>/api/agent/terminal-tab {command}`, machine agent only, opens a
300x40 tmux session running the login command and answers `{ tabId, url }`): it needs the signed-in person's runtime
session, shows the screen as text with its links clickable and takes typed text and a short list of keys. The UI opens
`consoleUrl` like any page under the base path (a new browser tab, with the ticket in subdomain mode). It is a terminal,
so `login.start` with `method: "console"` answers `policy_denied` when the policy has `terminal = false`; a console
older than two hours is closed when the next one is opened.

The hub does not pass on what it cannot vouch for, because the machine that wrote it may be hostile: `url` reaches the
UI only when it is `https` with no credentials or port and its host is exactly one of the provider's sign-in pages
(Claude: `claude.ai`, `console.anthropic.com`, `platform.claude.com`; Codex: `auth.openai.com`); `consoleUrl` only when it
is `/m/<this machine's id>/console/<16 hex>` (or `/m/<id>/?tab=<id>`); `userCode` only as letters, digits and dashes (up to
32); `error` is cut at 500 characters. A login that was waiting for a link it lost this way is sent as `failed` with a fixed
text («Машина прислала ссылку входа не на страницу поставщика — мы её скрыли…»). The UI checks again before it opens
anything.

State flow — Claude link: `starting` → `url` (`needsCode`) → after `login.code` `verifying` → `done` | `failed`.
Codex link: `starting` → `url` (with `userCode`) → `waiting` → `done` | `expired`. Console: `starting` → `waiting`
(`consoleUrl`) → `done` when the status turns `logged_in` (polled every 3 s, 15 min) | `expired`. One login per machine
at a time; a new `login.start` while one runs answers `busy`.

```ts
type KeyCheck = {
  provider: Provider;
  present: boolean;            // the variable is visible to a login shell of the account
  verdict: 'accepted' | 'rejected' | 'network' | 'absent';
  status: number | null;       // provider's HTTP status for the key check
  saved?: boolean;             // key.deliver: written to the env file
};
```

The key check is `GET /v1/models` with the key (`x-api-key` + `anthropic-version: 2023-06-01` for Anthropic, `Bearer`
for OpenAI), through the agent's proxy: 200 accepted, 401/403 rejected. Variable names: Claude `ANTHROPIC_API_KEY`,
Codex `OPENAI_API_KEY`.

### Sealed envelope (browser → machine)

The browser seals a key or a secret to the machine's X25519 key (`Machine.encKey`); the hub passes the JSON through.

```ts
type Envelope = { v: 1; epk: string; nonce: string; ct: string }; // base64 std, padded
```

1. Make an ephemeral X25519 key pair; `epk` is its raw 32-byte public key.
2. `shared = X25519(ephemeralPrivate, encKey)`.
3. `key = HKDF-SHA256(ikm = shared, salt = epk ‖ encKey, info = "harnessly-envelope-v1", length = 32)`.
4. `nonce` = 12 random bytes; `ct = AES-256-GCM(key, nonce, plaintext, aad)` (tag appended, as WebCrypto does).
5. `aad = "harnessly:" + machineId + ":" + purpose`, where `purpose` is `key:<provider>` for `key.deliver` and
   `env:<NAME>` for `env.deliver`. An envelope made for one machine or purpose does not open as another.
6. Plaintext: the key or the secret's value, UTF-8, ≤ 8 KiB.

Browser: WebCrypto `X25519` (`generateKey`, `deriveBits`), `HKDF`, `AES-GCM`. Machine: `crypto/ecdh`, `crypto/hkdf`,
`crypto/cipher`. `internal/hubproto` has `Seal`/`Open` and test vectors in `internal/hubproto/testdata/envelope.json`
(`[{ machineId, purpose, encPrivate, encKey, ephemeralPrivate, nonce, plaintext, envelope }]`) that the web test
(`web/app/hub/lib/seal.test.ts`) must reproduce with the same ephemeral key and nonce.

The hub distributes `encKey`, so a hub that is itself compromised could hand out its own key; sealing protects against
storage and logs, not against a malicious hub. The UI text («Ключ зашифруется в браузере и уйдёт прямо на машину. У
нас он не сохраняется.») is true under that reading.

Env names accepted by `env.deliver` are an allowlist, one rule for both sides (`hubproto.CheckEnvName`; the hub checks
first and answers 400 `invalid_request` with `details.field = "name"`, the machine checks again). The env files are
sourced into every agent launch, so a hub that could set `GIT_SSH_COMMAND`, `PYTHONPATH` or `PAGER` would run code on the
machine past the policy's `terminal = false`. A name is accepted when it matches `^[A-Z_][A-Z0-9_]{0,63}$`, ends in
`_TOKEN`, `_KEY`, `_SECRET`, `_PASSWORD`, `_PAT`, `_DSN` or `_USER` (`GH_TOKEN`, `GITLAB_TOKEN` pass) and is not `PATH`,
`HOME`, `SHELL`, `USER`, `LOGNAME`, `PWD`, `IFS`, `TMPDIR`, `*_PROXY`, `BASH_ENV`, `ENV`, `PROMPT_COMMAND`, `PS1`, `PS4`,
`ZDOTDIR`, `NODE_OPTIONS`, `NODE_PATH`, `NODE_EXTRA_CA_CERTS`, `JAVA_TOOL_OPTIONS`, `_JAVA_OPTIONS`, `GCONV_PATH`,
`BROWSER`, `PAGER`, `SSH_ASKPASS`, `EDITOR`, `VISUAL`, `GOPROXY`, `GOFLAGS`, `HF_ENDPOINT`, `GH_HOST`, a name containing
`_CA_`, or one with the prefixes `LD_`, `DYLD_`, `BASH_FUNC_`, `GIT_`, `LESS`, `SSL_CERT_`, `PYTHON`, `PERL`, `RUBY`,
`PIP_`, `UV_`, `DOCKER_`, `NPM_CONFIG_`, `CARGO_`, `CONDA_`, `ANTHROPIC_`, `OPENAI_` (keys go through `key.deliver`),
`HARNESSLY_`, `RUNTIME_`, `AGENT_`, `CODEX_`, `CLAUDE_`. An address is not a secret: `_URL` and `_HOST` names (`GITLAB_HOST`,
`PIP_INDEX_URL`, a registry mirror) are not accepted, because a variable that points a package manager or a CLI at another
server makes the machine fetch and run what that server serves. `env.remove` takes any well-formed name except the proxy
variables.

## The machine side

### Files

| Path | Mode | What |
| --- | --- | --- |
| `$AGENT_DATA_DIR/machine.json` | 0600 | `{ machineId, hubUrl, dialUrl, runtimeBasePath, profile, ed25519: <seed b64>, x25519: <private b64>, registeredAt }` |
| `$AGENT_DATA_DIR/agent-env/all.env`, `claude.env`, `codex.env` | 0600 | `KEY='value'` lines (single-quoted, `'` escaped as `'\''`): keys (`claude.env`/`codex.env`), secrets (`all.env`), proxy variables (scope's file) |
| `$AGENT_DATA_DIR/agent-env/proxy.json` | 0600 | the proxy settings with credentials |
| `$AGENT_DATA_DIR/agent-audit.log` | 0600 | one JSON line per changing operation, no secrets |
| `$AGENT_DATA_DIR/agent-link.json` | 0600 | what the running agent tells `harnessly-agent status` and the installer: linked or not, why; rewritten every 20 s (a file older than 60 s is an agent that is gone). No secret in it |
| `/etc/harnessly/agent.env` or `~/.config/harnessly/agent.env` | 0644 / 0600 | the folders the `harnessly-agent` commands use, so `sudo harnessly-agent status` looks where the service does |
| `/etc/harnessly/policy.toml` or `~/.config/harnessly/policy.toml` | root 0644 / user 0600 | the local policy |
| `disabled` next to the policy file, or `$AGENT_DATA_DIR/disabled` | | kill switch |

`AGENT_DATA_DIR` defaults to `~/.harnessly`, the runtime's data folder. **Launch lines source the env files**: the
runtime prefixes every Claude and Codex launch, its side chat and chat titles (and the agent prefixes every login and status command) with
`set -a; . <dir>/all.env; . <dir>/<provider>.env; set +a;` for the files that exist, so keys, secrets and the proxy
reach the agent CLI and nothing else needs the person's shell profile.

### policy.toml

```toml
# Read at start, on SIGHUP and when the file changes. Missing file = these defaults.
terminal = true
agent_login = true
keys = true
env = true
install = true
runtime_session = true
setup = true       # the environment list setting the machine up; a file without this key means false
peers = true       # messages between agents of different machines (peers.md); a file without this key means false
deny_routes = []   # e.g. ["/api/terminal", "/api/fs/write"]
```

A file the agent's account can write (the `full` profile's) is trusted only to narrow while the agent runs: a change that
allows more waits for `SIGHUP` or a restart. A root-owned file applies every change at once. With `terminal = false` the
route filter allows only a list of write routes and refuses the rest (and `POST /api/v2/cmd/decide`, the approval of a tool call, even though the chat is on that list), and the runtime, which the agent tells with `POST <base>/api/agent/policy`, types chat text only into a pane where an agent runs and refuses `!` lines; it never lets the runtime's file routes write the
policy, the kill switch, `machine.json`, the audit log or the agent's env files. See
[machine.md](machine.md#the-local-policy).

### Commands

The `cmd/agent` binary is installed as `harnessly-agent` (and `cmd/runtime` as `harnessly-runtime`), in
`/usr/local/bin` for profile `dir`, `~/.local/bin` for `full`, `/usr/local/bin` inside the container image.

| Command | What |
| --- | --- |
| `harnessly-agent register --hub <url> --token <hx_…> --profile <p> [--via command\|ssh\|local\|container] [--name <host name>] [--force\|--reuse]` | registers and writes `machine.json`; exits non-zero with the hub's message on failure. `--name` is the host name the machine reports (`RegisterRequest.hostname`); `--force` replaces an existing `machine.json`; `--reuse` keeps a valid one of the same hub and profile and sends nothing |
| `harnessly-agent unlink` / `gitkey-remove` | remove the machine from its hub (`DELETE /agent/v1`, signed) / take away the git key and the `~/.ssh/config` block the agent made |
| `harnessly-agent register --code-file <path> …` | same, the code read from a file (the local machine in compose) |
| `harnessly-agent off` / `on` / `status` | kill switch and a one-line state (`linked to <hub> as <machineId>`, `off`, `not registered`) |
| `harnessly-agent policy` / `version` | print the policy in force / the version |
| `harnessly-agent` (no arguments) | runs: with `machine.json` dials the hub with Ed25519; without it, v1 behaviour from the environment |

### install.sh

`curl -fsSL <hub>/install | sh -s -- --token <code> --profile dir|container|full [--name <n>] [--dry-run] [--re-register] [--uninstall [--purge]]` (`sudo sh` for `dir`)

POSIX `sh`, everything inside `main()` called on the last line. Steps: detect OS and arch → refuse Windows and
unsupported arch → (dir, container) check root or `sudo -n` → download binaries from `<hub>/dl/` and check SHA-256
against `manifest.json` → set up the profile (user, folders, units, policy file; or the container) → `harnessly-agent register`
→ start services → wait up to 60 s for the agent to report `linked` → print «Done: the machine will appear in harnessly.» (in Russian when the locale is). It
writes a manifest of everything it made that `--uninstall` removes: `/etc/harnessly/install-manifest` for `dir` (root-owned:
root runs `--uninstall` and must not trust a file the service user can replace), `~/.harnessly/install-manifest-container`
for `container`, `~/.harnessly/install-manifest` for `full`. `--uninstall` keeps the work folder and the `dir` user's home
unless `--purge`. `--dry-run` prints the plan without changing anything. The container profile needs the machine image
(`HARNESSLY_IMAGE`, set by the hub's `/install`, or `--image`); it registers from a one-off container and starts the
long-running one with `machine.json` already in its volume, so no code is left in its settings. Messages are English, or
Russian by `LANG`/`LC_ALL`/`HARNESSLY_LANG`; the line «Готово: машина появится в harnessly» is always printed.
`HARNESSLY_INSTALL_ROOT` puts every path under a folder (tests and image building; empty in real use). The `dir` runtime
unit has no `PrivateTmp` (the tmux server and the agents outlive the runtime process; tmux's socket is in
`/var/lib/harnessly/tmux`); the agent unit has it.

Ports on the machine: the runtime on `127.0.0.1:18022`, the agent on `127.0.0.1:18023` (next free if taken; written
into the units). Runtime environment: `RUNTIME_GATE_LISTEN`, `RUNTIME_GATE_UPSTREAM=` (standalone),
`RUNTIME_APP_BASE_PATH=<runtimeBasePath>`, `RUNTIME_HUB_URL=<hubUrl>`, `RUNTIME_PREVIEW_MODE=path`,
`RUNTIME_WORKSPACE_DIR` (dir: `/srv/harnessly/work`; full: `~/work`). Agent environment: `AGENT_PORT`,
`RUNTIME_PORT`. In Ed25519 mode the agent puts `runtimeBasePath` in front of the runtime routes it calls itself
(`AGENT_RUNTIME_API`, `AGENT_RUNTIME_STATUS`, `AGENT_RUNTIME_SYNC`, `AGENT_RUNTIME_STATE_CHANGED` defaults become
`/m/<id>/api/agent`, `/m/<id>/api/status`, …), since the runtime serves its API under its base path. Tunnelled
requests already carry the base path and pass the route filter unchanged, `X-Forwarded-*` included.

## Configuration

### Hub

| Variable | Default | What |
| --- | --- | --- |
| `HUB_LISTEN` | `0.0.0.0:8040` | HTTP listen address (TLS is the reverse proxy's) |
| `HUB_PUBLIC_URL` | required | the address people and machines use, e.g. `https://hub.example.com`, or with a path behind a proxy `https://example.com/harnessly` ([proxy.md](proxy.md)) |
| `HUB_DATABASE_URL` | `sqlite://$HUB_DATA_DIR/hub.db` | `sqlite:///abs/path.db` or `postgres://user:pass@host/db?sslmode=…` |
| `HUB_DB_SCHEMA` | not set | Postgres schema for the hub's tables instead of `public` ([migrations](migrations.md)) |
| `HUB_DB_POOLER` | not set | `transaction` behind PgBouncer in transaction mode: simple protocol, transaction-scoped migration lock |
| `HUB_DB_MIGRATE_URL` | not set | direct `postgres://` URL for the migrations when `HUB_DATABASE_URL` goes through a pooler |
| `HUB_DB_CHECK` | `warn` | `warn`, `strict` (refuse to start on a database newer than the binary or on schema drift; exit 70/71/72/73) or `off` |
| `HUB_DATA_DIR` | `/var/lib/harnessly-hub` | SQLite file, the `secret_key` file (unless `HUB_SECRET_KEY` is set) |
| `HUB_EDITION` | `self-hosted` | or `cloud` (needs `HUB_RUNTIME_DOMAIN`, `HUB_ORGS=on`, `HUB_ACCESS_ENFORCE=on` and `HUB_RESOURCE_ACCESS=on`; no SSH to private addresses) |
| `HUB_SIGNUP` | `open` (Helm chart: `invite`) | or `invite` |
| `HUB_ADMIN_EMAILS` | | comma-separated; an address counts when its owner proved it; empty = the first account is the admin, if it proved its email |
| `HUB_TRUSTED_PROXIES` | `127.0.0.1/32,::1/128` (compose: the network's gateway; Helm: none) | CIDRs whose `X-Forwarded-For`/`-Proto` are believed: as exact as the proxy |
| `HUB_SMTP_URL` | | `smtp://user:pass@host:587` (STARTTLS) or `smtps://…:465`; empty = codes and invite links go to the log, which the hub allows on plain http only: an https hub and the cloud edition refuse to start without it (`check-config` exits 2) |
| `HUB_MAIL_LOG` | | `allow`: accept codes and invite links in the log on an https hub or in the cloud edition; the hub warns at every start |
| `HUB_MAIL_FROM` | `harnessly <no-reply@<host>>` | |
| `HUB_PASSKEY` | `on` | `off` hides passkeys |
| `HUB_RP_ID` | public URL's host | WebAuthn RP ID |
| `HUB_RP_NAME` | `harnessly` | |
| `HUB_GITHUB_CLIENT_ID`, `HUB_GITHUB_CLIENT_SECRET` | | GitHub OAuth app |
| `HUB_GITHUB_URL` | `https://github.com` | GitHub Enterprise base |
| `HUB_YANDEX_CLIENT_ID`, `HUB_YANDEX_CLIENT_SECRET` | | Yandex ID app |
| `HUB_OIDC_PROVIDERS` | | comma-separated ids `[a-z0-9]+`; each needs `HUB_OIDC_<ID>_ISSUER`, `_CLIENT_ID`, `_CLIENT_SECRET`, optional `_NAME` (button text), `_SCOPES` |
| `HUB_RUNTIME_DOMAIN` | | e.g. `run.example.net`: subdomain mode, a domain that is not on the hub's registrable domain (a parent of the hub's host is refused; a same-site one is a warning, and the cloud edition refuses it unless `HUB_ALLOW_SAME_SITE_RUNTIME=1`); empty: path mode (only machines an instance administrator connected are opened; refused by the cloud edition) |
| `HUB_ALLOW_SAME_SITE_RUNTIME` | `0` | `1` accepts, in the cloud edition, a `HUB_RUNTIME_DOMAIN` on the hub's registrable domain (one site: the `__Host-` cookies and the cross-site checks narrow what a machine's script can do there, they do not remove it) |
| `HUB_DIST_DIR` | `/opt/harnessly/dist` | binaries and `manifest.json` served under `/dl/` |
| `HUB_WEB_PACKAGE_URL`, `HUB_WEB_PACKAGE_TOKEN` | (off) | the project API (`https://host/api/v4/projects/<id>`) and a `read_api` token: the hub takes the newest page package written by a tag pipeline into `HUB_DATA_DIR/web-package` and serves it at `/dl/web.json` |
| `HUB_CONTAINER_IMAGE` | | image for the container profile; empty hides it |
| `HUB_LOCAL_CODE_FILE` | | when set, the hub keeps a local registration code in this file (self-hosted «Эта машина»), mode `0600` in a `0700` folder |
| `HUB_LOCAL_CODE_GROUP` | | numeric group id that may read that file instead (`0640`, folder `0750`) |
| `HUB_SSH` | `on` | `off` hides «по SSH» |
| `HUB_SSH_ALLOW_PRIVATE` | `off` | `on` lets the SSH way reach private, loopback and link-local addresses (self-hosted only; the cloud edition ignores it) |
| `HUB_SECRET_KEY` | | at least 32 characters: seals the spaces' SSH keys; empty: a `secret_key` file in `HUB_DATA_DIR` |
| `HUB_ORGS` | `on` | organizations, tenants and teams ([orgs.md](orgs.md)): `on` — everyone; `off` — the schema is there, the endpoints answer 404 (the hub UI needs `on`: a person starts by making an organization). Any other value, the former `shadow` included, stops the hub at start |
| `HUB_ENV_FEATURES` | | environment and catalog ([environment.md](environment.md)): `env`, `catalog` (comma separated) or `all`; empty — off, the endpoints answer 404 `not_enabled` and no machine gets a list. Needs `HUB_ORGS` other than `off`; tool numbers need `HUB_USAGE_INGEST=on` |
| `HUB_HISTORY` | `on` | the people's chats in the hub ([history.md](history.md)): the machines' agents send their chat list and feeds, and the workspace reads them from here while a machine is off; `off`: the hub takes no chat and the workspace asks the home machine |
| `HUB_DB_BLOBS` | `db` | `s3`: the pictures of the chats and the audio of the dictation recordings are kept in the hub's bucket (`HUB_STORAGE=s3`, else `HUB_STORE_S3_*`) instead of the database, and the ones already there are moved in the background. Upgrade every replica before turning it on ([db-blobs.md](db-blobs.md)) |
| `HUB_AUDIT_DAYS` | not set | How many days a line of the audit journal (`audit_events`) is kept. Not set or `0`: for good, the hub never removes a line by itself. At least `30`: the lines older than that are removed in the background, 20 000 a pass at most. Take a copy of the table first when the journal has to be kept elsewhere |
| `HUB_HISTORY_DELETED_DAYS` | `30` | how many days the hub keeps its copy of a chat after the chat was deleted on its machine ([history.md](history.md), [data-owners.md](data-owners.md)); then a background sweep removes the copy with its turns, a little at a time. `0`: the copies of deleted chats are kept for good. `harnessly_hub_history_chats_purged_total` and `harnessly_hub_history_rows_purged_total` count what was removed |
| `HUB_VOICE_TAKES` | `off` | the people's dictation recordings («Записи» of the composer) kept in the hub ([voice-takes.md](voice-takes.md)); off: `voice/takes` answers 404 and the takes stay in the browser |
| `HUB_USAGE_INGEST` | `off` | `on`: the hub pulls the machines' spend facts ([usage.md](usage.md)) and keeps the price list; `off`: it never asks |
| `HUB_EFFICIENCY_REGRESSIONS` | | JSON array `[{id, metric, baseline, observed, band, addressee, created_at, batch_id?, fingerprint_from?, fingerprint_to?, diff?, seen_at?, state?, resolved_by?}]` of the regression alerts of the old evaluation (`state`: open, resolved). Read at every start; an alert whose `id` is stored is left as it is. Also readable from a file (`HUB_EFFICIENCY_REGRESSIONS_FILE`) |
| `HUB_ANALYTICS_CACHE` | `20s` | How long an answer of a heavy analytics screen (overview, spend, KPIs and their series, waste, effects of changes, people, the personal week and KPIs) is served as it is, per person, address and the person's rights; for 10 more minutes the old answer is served while a new one is computed behind it. `0` computes every request; a request with `Cache-Control: no-cache` always computes. The answer carries `X-Hub-Cache-Age` (seconds) |
| `HUB_EFFICIENCY_MARKERS` | | JSON array `[{key?, at, kind, title, detail?}]` of the dated changes the «Эффективность» screen draws over its charts (`kind`: model, claude, plugins, memory, rule, eval). Stored at every start; the same `key` replaces, never doubles. Also readable from a file (`HUB_EFFICIENCY_MARKERS_FILE`) |
| `HUB_EVENT_BUS` | `off` | The journal of events and its subscriptions ([event-bus.md](event-bus.md)): what the automations take is written to it first; the page `/events` and `<platform api>/events` read it |
| `HUB_EVENT_BUS_RETENTION` | `720h` | How long the journal keeps an event (an hour or more) |
| `HUB_EVENTS_EMIT_RATE` | `100:1000` | Default rate of a token that sends events (`POST /events`): events a second and the burst; one bucket per token in the database, shared by the replicas |
| `HUB_EVENTS_EMIT_MAX` | `1000:10000` | Ceiling of a token's own rate set when it is issued; seen by hub admins only |
| `HUB_SWITCHES` | | JSON array `[{feature, person?, machine?, enabled, note?}]` of rollout switch rows written at every start, signed `config:HUB_SWITCHES` (empty `person`/`machine` = anyone). The instance's repository turns a feature on pair by pair without an administrator's session; a row changed in `/api/admin/switches` goes back to the configured value on the next start, rows not named are left alone ([rollout-switches.md](rollout-switches.md)) |
| `HUB_MR_SOURCE_GITLAB_URL` | | GitLab (`https://git.example.com`) whose merged merge requests the hub polls for the KPI «деньги на MR», «время до MR», «MR на человека» ([analytics.md](analytics.md)); empty — nothing is polled. Needs the next two |
| `HUB_MR_SOURCE_GITLAB_GROUPS` | | comma separated group paths to poll (`team,team/sub`), subgroups included |
| `HUB_MR_SOURCE_GITLAB_TOKEN` | | token with `read_api` (also `_FILE`); never logged |
| `HUB_MR_SOURCE_GITLAB_SKILLS_PROJECT` | | project (`group/name`) of that GitLab whose `SKILL.md` files are the team's skills; the commits that changed them (merges left out, last 35 days) are read as facts of skill upkeep. The same pass also reads the revert commits of every project of the groups. Empty — no skill commits |
| `HUB_EFFICIENCY_TRACKER_URL` | | YouTrack (`https://tracker.example.com`) whose comments and issues in progress feed the hypotheses of the «Эффективность» screen; empty — not read. Needs the next two |
| `HUB_EFFICIENCY_TRACKER_TOKEN` | | permanent token that reads issues and activities (also `_FILE`); never logged |
| `HUB_EFFICIENCY_TRACKER_PROJECT` | | short name of the project whose issues count (`TCK`) |
| `HUB_LIMITS_ENFORCE` | `off` | limits on machines ([limits.md](limits.md#enforcement)): `off` — computed and shown only; `warn` — machines notify; `stop` — machines do not start chats past a limit |
| `HUB_CODEX_RESETS_URL` | `https://codex-resets.com/api/v1/status,https://gpt-resets.com/api/v1/status` | the open sources of the news of Codex resets, in the order they are asked ([machines-resources.md](machines-resources.md#the-news-of-codex-resets)); `off` asks nobody |
| `HUB_RATES_URL` | `https://www.cbr.ru/scripts/XML_daily.asp` | the Central Bank's daily rates the organizations' money is shown in ([analytics.md](analytics.md#money-and-periods)); `off` never fetches: dollars unless an admin put a rate in `currency_rates` |
| `HUB_AGENT_URL` | `HUB_PUBLIC_URL` | the address machines reach the hub at (`http(s)://host[:port][/path]`), when it differs from the people's one: the install command and script, registration, the signature of a machine's dial, the ssh install and the runtime domain use it; people's links, cookies and sign-in keep `HUB_PUBLIC_URL`; reported as `agentUrl` in `/api/config` |
| `HUB_INSTALLATION_FILE`, `HUB_INSTALLATION` | | the [installation document](installation.md), as a file or as its text; empty: none |
| `HUB_FEATURES_FORCE` | | comma-separated flags the instance decides for every organization: `name` forces on, `-name` forces off ([Feature flags](#feature-flags)) |
| `HUB_FEATURES_DEFAULT` | `org.events,machine.seats` built in | comma-separated flags that are on for every organization that has not chosen, on top of the built-in two: `name` adds one, `-name` takes a built-in one away |
| `HUB_PROXY_JWT_JWKS_URL` | | the identity provider's key set; setting it turns [proxy sign-in](#proxy-sign-in) on |
| `HUB_PROXY_JWT_AUDIENCE` | | required with the key set: the `aud` the token must carry |
| `HUB_PROXY_JWT_ISSUER` | | when set, the `iss` the token must carry |
| `HUB_PROXY_JWT_HEADER` | `Teleport-Jwt-Assertion` | the header the proxy passes the token in (`Authorization` takes `Bearer <token>`); the hub takes it off what it forwards to machines and previews |
| `HUB_PROXY_JWT_EMAIL_CLAIM` | `sub` | the claim that holds the person's email |
| `HUB_PEERS` | `off` | `on`: the hub carries messages between the agents of its machines ([peers.md](peers.md)); `off`: `/agent/peers/*` answer 404 |
| `HUB_BUILDERS` | `on` | `off`: no pool of builder machines and no heavy jobs: `/agent/jobs/*`, `/api/spaces/{id}/builders`, `/api/spaces/{id}/jobs` and `PUT /api/machines/{id}/builder` answer 404 ([builders.md](builders.md)) |
| `HUB_MIN_AGENT_VERSION` | | refuse older agents (426 / 4012) |
| `HUB_TERMS_URL` | | shown under the sign-up |
| `HUB_WEB_DIR` | | serve the UI from this folder instead of the embedded files (development) |
| `HUB_LOG_FORMAT` | `text` | Hub server logs, `text` or `json` |
| `HUB_LOG_LEVEL` | `info` | |
| `HUB_VERSION` | none | The release the hub says it is (`/healthz`, `/api/config`, the machines' manifest) when the binary was linked as a development build (`dev`, `dev-<commit>`): the deployment sets it from the image's tag |

Secrets (`*_SECRET`, `HUB_SMTP_URL`, `HUB_DATABASE_URL`, `HUB_SECRET_KEY`) may also be given as `<NAME>_FILE` pointing to a file.

### Agent (new)

| Variable | Default | What |
| --- | --- | --- |
| `AGENT_AUTH` | `auto` | `auto`: Ed25519 when `machine.json` exists, else HS256 (v1); `ed25519`, `hs256` force one |
| `AGENT_MACHINE_FILE` | `$AGENT_DATA_DIR/machine.json` | |
| `AGENT_POLICY_FILE` | `/etc/harnessly/policy.toml` if it exists, else `~/.config/harnessly/policy.toml` | |
| `AGENT_ENV_DIR` | `$AGENT_DATA_DIR/agent-env` | |
| `AGENT_RUNTIME_PEERS` | `<runtime base>/api/peers` | the runtime's inbox and directory of messages between machines ([peers.md](peers.md)) |
| `AGENT_HUB_PEERS` | | `on` lets an observe link take part in messages between machines |
| `AGENT_HUB_SETTINGS` | | `on` lets an observe link carry its owner's settings of harnessly ([settings-sync.md](settings-sync.md)) |
| `AGENT_HUB_JOBS` | | `on`: this machine runs the heavy jobs the hub places on it as a builder (feature `job.run`); `AGENT_JOBS_TOOLS`, `AGENT_JOBS_CAPS`, `AGENT_JOBS_SLOTS` set the tools, labels and slots ([builders.md](builders.md)) |
| `AGENT_HUB_DESIGN` | | `on` lets an observe link keep the designs' access and open tunnels to their guest read only ([design-access.md](design-access.md)) |
| `AGENT_HUB_HISTORY` | | `on` lets an observe link hand the machine's chats to the hub, beside the cluster's copy ([history.md](history.md)) |
| `AGENT_HUB_EVAL` | | `on` lets the hub run evaluation tasks on this machine in a sandbox, paid from the owner's subscription (Linux with bubblewrap; [eval.md](eval.md)) |

All v1 variables keep their meaning. In Ed25519 mode `AGENT_CLUSTER_URL` and `AGENT_RUNTIME_ID` are ignored, and the
agent starts even while the runtime has not written its secret yet (`runtime.session` answers `failed` until then).

### Runtime (new)

| Variable | What |
| --- | --- |
| `RUNTIME_PEER_RELAY_URL` | `http://127.0.0.1:<AGENT_PORT>/peers` on a hub's machine: the agent relays the runtime's messages to other machines ([peers.md](peers.md)) |
| `RUNTIME_HUB_URL` | the hub's public URL; goes into the page config as `hubUrl`. With it set a hub signs the people in: `GET /api/auth/setup` answers `{ needsSetup: false, requiresAuth: false, hostEnvLocked: false }` and `POST` answers 400, because a first-run password would replace the secret the agent signs page sessions with. The page offers no password setup or login (`hubUrl` is the cue) |

## UI routes

The hub serves `web/dist-hub/index.html` for each of these paths and the files under `/assets/`. In the table, «calls»
lists the endpoints a screen uses; every screen first calls `GET /api/config` and `GET /api/me` (401 = signed out).

| Route | Screen (mockup step) | Calls |
| --- | --- | --- |
| `/` | redirect: signed out → `/signin`; no space → `/new`; else last space `/s/<slug>` (or its setup step if `onboardingStep ≠ done`) | |
| `/signin`, `/signup` | «Аккаунт»: «Вход в harnessly» / «Создайте аккаунт»; passkey, GitHub, Яндекс, OIDC buttons as configured; email → «Отправили код на …» → six-digit code; `?error=` shown | `auth/email/start`, `auth/email/verify`, `auth/passkey/login/*`, `auth/oauth/*/start` |
| `/invite/<token>` | invitation: space and inviter, «Войти и присоединиться» | `GET /api/invites/<token>`, then sign-in, then `POST …/accept` |
| `/new` | «Пространство»: «Как назовём пространство?», invites by email and «Скопировать ссылку» | `POST /api/spaces`, `POST …/invites`, `POST …/invites/link`, `PATCH /api/spaces/<id>` (`onboardingStep: 'machines'`) |
| `/s/<slug>/setup/machines` | «Машины»: «Эта машина» / «Свой сервер» / «по SSH» / Teleport (disabled) / «Наша ВМ» (disabled); profile choice; command; machines appearing | `GET …/machines`, `POST …/machines/codes`, `POST …/machines/local`, `POST …/machines/ssh`, SSE |
| `/s/<slug>/setup/agents` | «Агенты»: per machine tabs, Claude Code / Codex / Gemini «Скоро»; install plan; provider failure and proxy form; login by link / console / key | `GET /api/machines/<id>/agents`, `…/install`, `…/check`, `…/login`, `…/logins/<id>/code`, `…/key`, `…/key/verify`, `…/proxy`, SSE |
| `/s/<slug>/setup/access` | «Доступы»: GitHub, GitLab, SSH-ключ для Git, Секреты; «Пропустить» | `POST /api/machines/<id>/env` (each machine), `POST /api/machines/<id>/gitkey` |
| `/s/<slug>/setup/done` | «Всё готово»: summary, «Открыть первый чат» | `PATCH /api/spaces/<id>` (`onboardingStep: 'done'`), `GET /api/machines/<first>/open` |
| `/s/<slug>` | space home: machines with status and «Открыть», «Добавить машину» | `GET …/machines`, SSE, `GET /api/machines/<id>/open` |
| `/s/<slug>/settings` | members and invites, machines (rename, remove, agents), space name | members/invites/machines endpoints |
| `/settings` | the person: name, passkeys, linked sign-ins, sign out | `/api/me*`, `auth/oauth/*/start?intent=link`, `auth/logout` |

The «Аккаунт» step is `/signup` or `/signin`; «Пространство» is `/new`; the step bar (Шаг N из 6) is drawn from the
route. The runtime page (`/m/<id>/…`) is not part of the hub UI: it is the runtime's page; with `hubUrl` in its config
its name at the top of the sidebar links back to the hub (`<hubUrl>/`), and its sign-out posts to its own
`POST <base>/api/auth/logout` (the hub answers it, see Runtime proxy, and works in both runtime modes without a
cross-origin post) and then goes to `<hubUrl>/signin`. When its session is gone (the hub answered the page's first request
with a redirect to its sign-in) it goes to `<hubUrl>/signin?next=<path>`; `/m/…` is a valid `next`, taken with a full page
load.

The profile choice and the full-access confirmation come before the command, not after a machine connects as the
mockup draws it.
