# Workspace UI extensions v1

The installation operator supplies one public JSON document. The workspace uses the built-in copy when no file is set. This does not turn on machine trust or change who can connect, approve, or access a machine.

## Deploy

Use the [sample document](../../examples/workspace-ui/instance.json) directly, or copy [the example script](../../examples/workspace-ui/company.mjs) outside the repository. The compiler is [one source file](../../tools/workspace-ui/v1.mjs). No npm install, browser plug-in or frontend build is required.

```sh
COMPANY_PORTAL=https://infra.example.org node tools/workspace-ui/v1.mjs /path/to/company.mjs > instance.tmp && mv instance.tmp instance.json
```

Run only a trusted script in your deployment environment. It has the permissions of that process. Bring just the JSON file into a restricted installation, mounted read-only. Configure the hub and restart it.

```sh
HUB_UI_EXTENSIONS_FILE=/etc/harnessly/instance.json
```

Inline JSON in `HUB_UI_EXTENSIONS` takes precedence. Invalid configuration stops hub startup. An installation administrator can inspect the effective document in the hub's capabilities screen. For an independent runtime use `RUNTIME_UI_EXTENSIONS_FILE` instead. It logs an error and uses defaults on invalid input. The hub always replaces machine-supplied configuration on its workspace origin, including when no home machine is available. The file is public to users of the page. Never include credentials, private tokens, user data or signed links.

## Stable contract

| ID | When shown |
| --- | --- |
| `workspace.unavailable` | Workspace startup failed |
| `machines.empty` | No usable machine has been added |
| `machines.needsTrust` | The selected machine needs approval |
| `machines.blocked` | Connection requires an installation administrator |
| `machines.offline` | No machine responds to a new conversation |

The script exports a default function receiving `api`. Check `api.version` and `api.has(id)` before using optional additions. The function can read local deployment rules and files. Only its output reaches the client.

- `api.text.override(id + '.title', text)` sets a plain heading (120 characters). The last call wins.
- `api.text.override(id + '.description', text)` allows 1600 characters, line breaks, **bold**, *italic*, lists starting with `- `, and `[label](https://example.org)`. HTML is displayed as text.
- `api.slots.register(id + '.actions', {type: 'link', label, href})` adds up to two links per message, in order. A label takes up to 48 characters. Use absolute HTTPS addresses without credentials, up to 2048 bytes.
- `api.when({locale: 'ru'}, ru => { ... })` receives the same text and slot methods. Exact matching language rules apply in declaration order. Supplied fields replace individual defaults, including the whole list of links. Omit a field to inherit it.

The JSON has `schemaVersion: 1`, a `messages` object keyed by ID and optionally up to 32 `rules` with `locale` and `messages`. The limit is 64 KiB of UTF-8. Browser code does not execute external scripts or custom handlers. Permission checks, the built-in action, retries and routing stay in core.

Keep v1 IDs and semantics stable. Add optional keys only. Older readers ignore unknown fields and slots. A breaking change needs a separate major-version reader and compiler alongside v1. Keep the previous file when upgrading. To roll back, restore it or unset the configuration and restart. Older clients without this feature continue with their built-in messages.
