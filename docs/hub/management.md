# Manage the hub from a chat

Use `harnessly hub help` for examples, `harnessly hub catalog` for the supported operations and
`harnessly hub guide orgs` for request fields and roles. The same command reads the api, analytics, limits,
environment, rollout-switches and own-work guides offline. The catalog is the subset available to agents.
Personal runtime preferences still use `harnessly settings`.

For a single-use invitation valid for two days, replace SPACE and TEAM with IDs before running:

```sh
harnessly hub call POST /api/spaces/SPACE/invites/link '{"days":2,"maxUses":1,"teamId":"TEAM"}'
```

The JSON object may also follow --body. Use `harnessly hub help` to check CLI syntax before proposing a call.
Observe links can submit requests to the hub. They cannot accept incoming runtime tunnels.

1. On a linked machine, submit `harnessly hub batch '[{"method":"GET","path":"/api/me"},{"method":"GET","path":"/api/orgs"}]'`.
   The response includes a pending request id and a URL. Share the URL privately with the person.
   Only the current machine owner, signed into that hub, can review and approve the exact operations.
   Never automate that click. On a shared machine others may see the results. Avoid sensitive data there.
2. Run `harnessly hub result ID` after the decision. While pending, poll every few seconds. The request
   expires ten minutes after submission. A final result is retrievable once. Stop on declined.
   For done, inspect each HTTP status and JSON body in results. A batch of 1–12 calls stops at the first
   non-2xx response. Earlier calls stay applied. An expired, lost or oversized result (result_too_large,
   256 KiB combined plaintext) does not establish failure. Read back the state before attempting changes.
3. Use `GET /api/orgs/ORG` for visible tenants, teams and rights. A space is a tenant. A lead can manage
   membership of their team. Creating teams needs tenant administration. Inviting needs space owner access.
   A link or email invitation takes one teamId. After acceptance add further memberships with
   `PUT /api/orgs/ORG/teams/TEAM/members/USER` and body `{}`. Do not expose invitation URLs to bystanders.
4. For analytics use `GET /api/orgs/ORG/people?scope=team:TEAM&period=week` (money permission).
   Use day, week or month. Inspect the catalog and env for a tenant before changing an entry.
   To add one, POST to /api/orgs/ORG/env/entries with
   `{"layer":"team","scopeId":"TEAM","itemId":"ITEM","enabled":true}`.
   For installation rollout settings read /api/admin/switches first, then PUT
   `{"feature":"FEATURE","person":"user@example.com","enabled":true,"note":"Reason"}`.
   An empty person and machine target everyone. Only use the requested scope.
5. For a VM, list /api/spaces/SPACE/machines, check normal access first. When permitted and needed,
   POST /api/machines/VM/debug with a truthful reason of 10–500 characters. The hub logs the opening,
   notifies the owner and returns opening.until. With runtime.fleet enabled, include a subsequent
   GET /api/v2/machines?machine=VM in the batch to read the live runtime snapshot through the normal proxy.
   Use GET /api/machines/VM/debug for the opening history. No shell, browser session tickets or unrestricted
   runtime proxy are exposed. A feature may be disabled or a role may change. Respect 403 and 404.
   Never send credentials in a request. Operations and arguments are visible for review.

## Go SDK

Import `github.com/ly-solutions/harnessly/clients/hubsdk`. Install the matching harnessly CLI on PATH.
The SDK works without browser cookies or a bearer token. Example in a function returning error:

```go
pending, err := hubsdk.Submit(ctx, hubsdk.Call{
    Method: "POST", Path: "/api/spaces/"+space+"/invites/link",
    Body: json.RawMessage(`{"days":2,"maxUses":1,"teamId":"TEAM"}`),
})
if err != nil { return err }
fmt.Println(pending.URL) // show privately to the requester
for {
    select {
    case <-ctx.Done(): return ctx.Err()
    case <-time.After(5*time.Second):
    }
    reply, err := hubsdk.ResultFor(ctx, pending.ID)
    if err != nil { return err }
    if reply.State == "pending" { continue }
    if reply.State != "done" || len(reply.Results) != 1 { return fmt.Errorf("review %s", reply.State) }
    if reply.Results[0].Status != 201 { return fmt.Errorf("invitation HTTP %d", reply.Results[0].Status) }
    return nil // use reply.Results[0].Body privately
}
```
