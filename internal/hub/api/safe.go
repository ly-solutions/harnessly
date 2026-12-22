package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/features"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/sources"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hub/switches"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/secrets"
)

// errPersonChanged: the machine asks for one person and is another's by now. It has to ask whose it is again.
var errPersonChanged = httpx.New(http.StatusConflict, hubproto.CodePersonChanged, "У машины сменился владелец")

var errSafeOff = httpx.New(http.StatusNotFound, "not_enabled", "Сейф хаба не включён")

// safeAudit is what the journal says of a request: what was done to which secret by whose machine, never a value.
var safeAudit = map[string]string{
	hubproto.SecretsRead:   "secret.read",
	hubproto.SecretsWrite:  "secret.write",
	hubproto.SecretsDelete: "secret.delete",
	hubproto.SecretsRef:    "secret.ref",
	hubproto.SecretsConn:   "secret.conn",
	hubproto.SecretsSwap:   "secret.write",
}

// secretReadWindow is how long the reads of one secret by one machine with one outcome stay one line of the journal: a
// runtime reads its records again in the background every few minutes, and those reads were nearly the whole journal.
const secretReadWindow = time.Hour

// agentSecrets is POST /agent/secrets: a machine, proving itself with its own key over the body, reads or changes the
// secrets of its owner in the hub's safe (docs/safe.md, "The hub's safe"). The folder is the hub's choice, from the
// machine it verified; a value read comes back sealed to the machine's key.
func (h *Hub) agentSecrets(w http.ResponseWriter, r *http.Request) error {
	body, err := io.ReadAll(io.LimitReader(r.Body, hubproto.MaxSecretsBody+1))
	if err != nil {
		return httpx.Invalid("body", "Не удалось прочитать запрос")
	}
	if len(body) > hubproto.MaxSecretsBody {
		return httpx.New(http.StatusRequestEntityTooLarge, "too_large", "Слишком большой запрос")
	}
	m, err := h.Dialer.AdmitSecrets(r, body)
	if err != nil {
		return err
	}
	ctx := r.Context()
	sp, err := h.db.S().SpaceByID(ctx, m.SpaceID)
	if err != nil {
		return err
	}
	org := sp.OrgID
	if org == "" {
		org = "space:" + sp.ID
	}
	var req hubproto.SecretsRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return httpx.Invalid("body", "Некорректный запрос")
	}
	if req.Op == hubproto.SecretsConn {
		// The key of a managed connection: an OAuth token needs no safe; a key from the safe needs it on (connSecret).
		return h.connSecret(w, r, m, sp, req)
	}
	if h.Safe == nil || !h.Features.On(ctx, org, features.SecretsVault) {
		return errSafeOff
	}
	if req.Op == hubproto.SecretsWho {
		return h.safeWho(w, r, m)
	}
	if req.Person != "" && req.Person != hubproto.PersonTag(m.CreatedBy) {
		return errPersonChanged
	}
	if secrets.ValidSysName(req.Name) && !h.sysRecordOn(ctx, req.Name, m.CreatedBy, m.ID, req.Person != "") {
		return safeError(&secrets.Refusal{Reason: secrets.ReasonDenied})
	}
	broker := h.Safe
	if req.Op == hubproto.SecretsRef {
		refs, err := h.refPrefixes(ctx, sp)
		if err != nil {
			return err
		}
		broker = broker.For(refs)
	}
	var names []string
	var data map[string]string
	var lease string
	switch {
	case isLeaseOp(req.Op):
		lease, err = h.safeLease(ctx, broker, m.CreatedBy, req)
	case req.Op == hubproto.SecretsDelete:
		err = h.safeForget(ctx, broker, m.CreatedBy, req)
	default:
		names, data, err = broker.Do(ctx, m.CreatedBy, req)
	}
	if action, ok := safeAudit[req.Op]; ok && !quietRead(req, err) {
		target := req.Name
		if req.Op == hubproto.SecretsRef {
			target = req.Path
		}
		outcome := "ok"
		if err != nil {
			outcome = secrets.ReasonOf(err)
		}
		// The journal is the hub's record of who got what; a failure to write it is logged, not shown to the machine.
		line := &store.AuditEvent{
			OrgID: sp.OrgID, SpaceID: sp.ID, ActorID: m.CreatedBy, ScopeKind: store.ScopeTenant, ScopeID: sp.ID,
			Action: action, TargetKind: "secret", TargetID: target,
			After: mustJSON(map[string]string{"machine": m.ID, "outcome": outcome}), At: time.Now().UTC(),
		}
		var aerr error
		if req.Op == hubproto.SecretsRead {
			_, aerr = h.db.S().AddRepeatedRead(ctx, line, line.At.Add(-secretReadWindow))
		} else {
			aerr = h.db.S().AddAudit(ctx, line)
		}
		if aerr != nil {
			h.log.Warn("safe: journal not written", "machine", m.ID, "action", action, "err", aerr)
		}
	}
	if err != nil {
		h.log.Info("safe: refused", "machine", m.ID, "op", req.Op, "reason", secrets.ReasonOf(err), "err", err)
		return safeError(err)
	}
	if isLeaseOp(req.Op) {
		return writeLease(w, lease)
	}
	return writeSealed(w, r, m, names, data)
}

// quietRead: a machine looks at its person's lists every few minutes. They hold no secret, and the journal would hold
// little else: a look that was answered, the answer that there is no list yet among them, is not written there. Every
// change of a list is.
func quietRead(req hubproto.SecretsRequest, err error) bool {
	return (err == nil || secrets.ReasonOf(err) == secrets.ReasonNotFound) && req.Op == hubproto.SecretsRead && secrets.ValidSysName(req.Name)
}

// safeWho answers whose machine asks: a tag of its owner, whether somebody else had it before, and since when it is
// theirs. AdmitSecrets has refused a revoked or disabled machine, one its owner did not accept and one whose owner is
// off; a machine nobody owns passes there and is refused here.
func (h *Hub) safeWho(w http.ResponseWriter, r *http.Request, m store.Machine) error {
	if m.CreatedBy == "" {
		return safeError(&secrets.Refusal{Reason: secrets.ReasonDenied})
	}
	if _, err := h.db.S().UserByID(r.Context(), m.CreatedBy); errors.Is(err, store.ErrNotFound) {
		return safeError(&secrets.Refusal{Reason: secrets.ReasonDenied})
	} else if err != nil {
		return err
	}
	out := hubproto.SecretsAnswer{Person: hubproto.PersonTag(m.CreatedBy), Leases: true}
	before, since := m.Before()
	if out.Handed = before != ""; since != nil {
		out.Since = since.UnixMilli()
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

// writeSealed answers a request of the safe: the names, or the data sealed to the machine's key and to the request.
func writeSealed(w http.ResponseWriter, r *http.Request, m store.Machine, names []string, data map[string]string) error {
	w.Header().Set("Cache-Control", "no-store")
	if data == nil {
		httpx.WriteJSON(w, http.StatusOK, hubproto.SecretsAnswer{Names: names})
		return nil
	}
	encPub, err := base64.StdEncoding.DecodeString(m.EncPub)
	if err != nil {
		return httpx.New(http.StatusConflict, "no_key", "У машины нет ключа для сейфа")
	}
	auth, _ := hubproto.ParseDialHeader(r.Header.Get("Authorization"))
	plain, _ := json.Marshal(data)
	sealed, err := hubproto.SealSecret(encPub, m.ID, auth.Nonce, plain)
	if err != nil {
		return httpx.New(http.StatusRequestEntityTooLarge, "too_large", "Значение не помещается")
	}
	httpx.WriteJSON(w, http.StatusOK, hubproto.SecretsAnswer{Sealed: sealed})
	return nil
}

// sysSwitches are the rollout switches each of harnessly's records needs. The first two lay behind connections-shared
// before the accounts had a switch of their own, so a row that turned it off still blocks all of them.
var sysSwitches = map[string][]string{
	secrets.SysConnections: {switches.ConnectionsShared},
	secrets.SysProviders:   {switches.ConnectionsShared, switches.ProvidersShared},
	secrets.SysMCP:         {switches.ConnectionsShared, switches.MCPShared},
}

// sysRecordOn says whether a machine may keep harnessly's record name in its owner's folder: every switch of the
// record is on, by the owner and the machine (docs/hub/rollout-switches.md). A machine that did not name the person it
// reads or writes for (named: false) is of before the question and does not know what on it is a previous owner's: it
// gets a record only where a row turned the lists on for it, as before they were on by themselves.
func (h *Hub) sysRecordOn(ctx context.Context, name, ownerID, machineID string, named bool) bool {
	need := sysSwitches[name]
	if len(need) == 0 || h.Switches == nil {
		return false
	}
	u, err := h.db.S().UserByID(ctx, ownerID)
	if err != nil {
		return false
	}
	if !named && !h.Switches.RowOn(ctx, switches.ConnectionsShared, u.Email, machineID) {
		return false
	}
	for _, feature := range need {
		if !h.Switches.On(ctx, feature, u.Email, machineID) {
			return false
		}
	}
	return true
}

// refPrefixes are the folders the machines of a tenant may read as references: its own list and the one for every tenant
// (HUB_SECRETS_ORG_REF_PREFIXES), and HUB_SECRETS_REF_PREFIXES for the tenants it can mean. That list names no
// organization. Every organization and every space outside any that was there before the folders became per organization
// keeps it (store.SafeRefTenant). Besides them: a space outside any organization has it while the hub has one
// organization at most; an organization has it only on an installation that had no tenant then, as the only or the oldest.
func (h *Hub) refPrefixes(ctx context.Context, sp store.Space) ([]string, error) {
	key := sp.OrgID
	if key == "" {
		key = "space:" + sp.ID
	}
	refs := slices.Concat(h.cfg.SafeOrgRefPrefixes["*"], h.cfg.SafeOrgRefPrefixes[key])
	st := h.db.S()
	keys := []string{"space:" + sp.ID}
	if sp.OrgID != "" {
		keys = append(keys, sp.OrgID)
	}
	shared, upgraded, err := st.SafeRefTenant(ctx, keys...)
	if err != nil {
		return nil, err
	}
	if !shared && (sp.OrgID == "" || !upgraded) {
		orgs, err := st.AllOrgs(ctx)
		if err != nil {
			return nil, err
		}
		shared = len(orgs) <= 1 || sp.OrgID == orgs[0].ID
	}
	if shared {
		refs = append(refs, h.Safe.RefPrefixes...)
	}
	return refs, nil
}

// safeError is the answer to a refusal, its reason as the code (the agent turns it back into the same refusal).
func safeError(err error) error {
	reason := secrets.ReasonOf(err)
	status := map[string]int{
		secrets.ReasonNotFound:    http.StatusNotFound,
		secrets.ReasonExists:      http.StatusConflict,
		secrets.ReasonDenied:      http.StatusForbidden,
		secrets.ReasonBadName:     http.StatusBadRequest,
		secrets.ReasonEmpty:       http.StatusBadRequest,
		secrets.ReasonTooLarge:    http.StatusRequestEntityTooLarge,
		secrets.ReasonUnavailable: http.StatusServiceUnavailable,
		secrets.ReasonLeaseLost:   http.StatusConflict,
		secrets.ReasonBusy:        http.StatusConflict,
	}[reason]
	if status == 0 {
		status, reason = http.StatusBadGateway, secrets.ReasonFailed
	}
	return httpx.New(status, "safe_"+reason, "Сейф отказал: "+reason)
}

// safeOrg is the organization whose switches a space's safe follows.
func safeOrg(sp store.Space) string {
	if sp.OrgID == "" {
		return "space:" + sp.ID
	}
	return sp.OrgID
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// connSecret is the safe's conn: the key of a managed connection, read from its owner's folder for the machine that
// holds its binding now and for no other (docs/hub/sources.md «Ключи»). The journal says which machine got
// the key of which connection, so a revoked machine's keys can be named and issued again.
func (h *Hub) connSecret(w http.ResponseWriter, r *http.Request, m store.Machine, sp store.Space, req hubproto.SecretsRequest) error {
	ctx := r.Context()
	if h.Sources == nil {
		return errSafeOff
	}
	owner, name, auth, err := h.Sources.ConnSecret(ctx, m.ID, req.Name, req.Path, req.Binding)
	outcome := "ok"
	var data map[string]string
	if err == nil && auth.Kind == hubproto.AuthOAuth2Code {
		// OAuth: the hub's own short access token, refreshed first when it is about to end (HRN-1822 «OAuth в хабе»).
		var tok string
		var exp int64
		if tok, exp, err = h.Sources.OAuthAccess(ctx, req.Name); err == nil {
			data = map[string]string{"kind": hubproto.AuthBearer, "value": tok, "oauth": "1"}
			if exp > 0 {
				data["expires"] = strconv.FormatInt(exp, 10)
			}
		}
	} else if err == nil && req.Binding != nil && req.Path == "" && auth.Kind == hubproto.AuthNone {
		data = map[string]string{"kind": hubproto.AuthNone}
	} else if err == nil && (h.Safe == nil || !h.Features.On(ctx, safeOrg(sp), features.SecretsVault)) {
		err = errSafeOff
	} else if err == nil {
		var got map[string]string
		_, got, err = h.Safe.Do(ctx, owner, hubproto.SecretsRequest{Op: hubproto.SecretsRead, Name: name})
		if err == nil {
			value := got["value"]
			if value == "" && len(got) == 1 {
				for _, v := range got {
					value = v
				}
			}
			if value == "" {
				err = &secrets.Refusal{Reason: secrets.ReasonNotFound}
			}
			data = map[string]string{"kind": auth.Kind, "value": value}
			if auth.Header != "" {
				data["header"] = auth.Header
			}
		}
	}
	if err == nil && req.Binding != nil {
		// Vault access and OAuth refresh can take time. Recheck after them before sealing the answer.
		_, _, _, err = h.Sources.ConnSecret(ctx, m.ID, req.Name, req.Path, req.Binding)
		if err == nil {
			data["binding_epoch"] = strconv.FormatInt(req.Binding.Epoch, 10)
			data["binding_version"] = strconv.FormatInt(req.Binding.Version, 10)
		}
	}
	if err != nil {
		outcome = secrets.ReasonOf(err)
		if errors.Is(err, sources.ErrNotHolder) || errors.Is(err, sources.ErrNotFound) {
			outcome = "not_holder"
		}
	}
	if aerr := h.db.S().AddAudit(ctx, &store.AuditEvent{
		OrgID: sp.OrgID, SpaceID: sp.ID, ActorID: m.CreatedBy, ScopeKind: store.ScopeTenant, ScopeID: sp.ID,
		Action: safeAudit[hubproto.SecretsConn], TargetKind: "connection", TargetID: req.Name,
		After: mustJSON(map[string]string{"machine": m.ID, "outcome": outcome}),
	}); aerr != nil {
		h.log.Warn("safe: journal not written", "machine", m.ID, "action", "secret.conn", "err", aerr)
	}
	var oe *sources.OAuthError
	switch {
	case errors.As(err, &oe):
		return httpx.New(http.StatusUnauthorized, oe.Code, oe.Message)
	case errors.Is(err, errSafeOff):
		return err
	case errors.Is(err, sources.ErrNotHolder) || errors.Is(err, sources.ErrNotFound):
		return safeError(&secrets.Refusal{Reason: secrets.ReasonDenied, Err: err})
	case errors.Is(err, sources.ErrInvalid):
		return safeError(&secrets.Refusal{Reason: secrets.ReasonNotFound, Err: err})
	case err != nil:
		return safeError(err)
	}
	return writeSealed(w, r, m, nil, data)
}

// connCaller is who an agent's request to /agent/conn comes from: the machine, its owner, and the organization of the
// machine's space.
func (h *Hub) connCaller(r *http.Request, m store.Machine) (sources.Caller, error) {
	sp, err := h.db.S().SpaceByID(r.Context(), m.SpaceID)
	if err != nil {
		return sources.Caller{}, err
	}
	return sources.Caller{Machine: m.ID, User: m.CreatedBy, Org: sp.OrgID}, nil
}

// localToolsOn says a machine may publish its connections with their keys left on it: the rollout switch
// connections-local-tools, by the machine's owner and the machine.
func (h *Hub) localToolsOn(ctx context.Context, by sources.Caller) bool {
	if h.Switches == nil {
		return false
	}
	u, err := h.db.S().UserByID(ctx, by.User)
	if err != nil {
		return false
	}
	return h.Switches.On(ctx, switches.ConnectionsLocalTools, u.Email, by.Machine)
}

// hookSecret reads a managed webhook's signing secret from its owner's folder of the hub's safe (HRN-1822 stage 4): the
// hub checks the signature itself. A secret that is not there is sources.ErrNotFound (the sender gets 401).
func (h *Hub) hookSecret(ctx context.Context, owner, name string) (string, error) {
	if h.Safe == nil {
		return "", errSafeOff
	}
	_, got, err := h.Safe.Do(ctx, owner, hubproto.SecretsRequest{Op: hubproto.SecretsRead, Name: name})
	if err != nil {
		if secrets.ReasonOf(err) == secrets.ReasonNotFound {
			return "", sources.ErrNotFound
		}
		return "", err
	}
	value := got["value"]
	if value == "" && len(got) == 1 {
		for _, v := range got {
			value = v
		}
	}
	if value == "" {
		return "", sources.ErrNotFound
	}
	return value, nil
}
