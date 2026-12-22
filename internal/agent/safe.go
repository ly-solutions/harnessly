package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/secrets"
)

const safeTimeout = 20 * time.Second

// SafeRoute is the loopback route the runtime asks the hub's safe through.
const SafeRoute = "/secrets/hub"

// SafeAnswer is what the loopback route gives the runtime: the names, or the data read, opened here.
type SafeAnswer struct {
	Names []string          `json:"names,omitempty"`
	Data  map[string]string `json:"data,omitempty"`
	// Person, Handed and Since answer hubproto.SecretsWho: whose machine this is.
	Person string `json:"person,omitempty"`
	Handed bool   `json:"handed,omitempty"`
	Since  int64  `json:"since,omitempty"`
	// Leases and Lease are hubproto.SecretsAnswer's.
	Leases bool   `json:"leases,omitempty"`
	Lease  string `json:"lease,omitempty"`
}

// Why the hub's safe or this machine's agent refused, for a caller that says it in the person's language (SafeSays).
const (
	// SafeNotEnabled: the hub keeps no safe for this machine.
	SafeNotEnabled = "not_enabled"
	// SafeRelink: the machine was handed over or registered with another person's code, and its owner has not accepted it.
	SafeRelink = hubproto.CodeRelinkRequired
	// SafeOwnerOff: the account of the machine's owner is switched off.
	SafeOwnerOff = "owner_disabled"
	// SafeRecordOff: the hub refused the record itself; its switch is off for the person or the machine.
	SafeRecordOff = "safe_denied"
	// SafeKillSwitch and SafePolicy: this machine's own word, given before anything goes to the hub.
	SafeKillSwitch = "kill_switch"
	SafePolicy     = "policy"
)

// SafeSays is a refusal's words with the code of what refused ("" when there is none).
type SafeSays struct{ Code, Text string }

func (s *SafeSays) Error() string { return s.Text }

// SafeCode is the code an error of the hub's safe carries, or "".
func SafeCode(err error) string {
	var s *SafeSays
	if errors.As(err, &s) {
		return s.Code
	}
	return ""
}

// refusalFrom is the refusal a hub's error code carries back (safe_<reason>), or unavailable when it says none.
func refusalFrom(status int, raw []byte) error {
	var e struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(raw, &e)
	if reason, ok := strings.CutPrefix(e.Error, "safe_"); ok && reason != "" {
		return &secrets.Refusal{Reason: reason, Err: &SafeSays{e.Error, "the hub's safe refused: " + reason}}
	}
	switch {
	case e.Error == SafeRelink:
		return &secrets.Refusal{Reason: secrets.ReasonDenied, Err: &SafeSays{e.Error, "the hub keeps the owner's secrets from this machine's keys: its owner has to accept the machine in the hub's web page or register it again with their own code (the install command with --re-register)"}}
	case e.Error == SafeOwnerOff:
		return &secrets.Refusal{Reason: secrets.ReasonDenied, Err: &SafeSays{e.Error, "the account of the machine's owner is switched off"}}
	case e.Error == hubproto.CodePersonChanged:
		return &secrets.Refusal{Reason: secrets.ReasonUnavailable, Err: &SafeSays{e.Error, "the machine has another owner by now"}}
	case e.Error == SafeNotEnabled:
		return &secrets.Refusal{Reason: secrets.ReasonUnavailable, Err: &SafeSays{e.Error, "the hub's safe is not switched on for this machine"}}
	case status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusLocked:
		return &secrets.Refusal{Reason: secrets.ReasonDenied, Err: fmt.Errorf("the hub did not accept this machine: HTTP %d", status)}
	}
	return &secrets.Refusal{Reason: secrets.ReasonUnavailable, Err: fmt.Errorf("the hub's safe answered HTTP %d", status)}
}

// RequestSafe sends one request to the hub's safe (POST /agent/secrets on the host the dial URL points at), signed with
// the machine's key over the body, and opens what comes back sealed. Every error is a secrets.Refusal.
func RequestSafe(ctx context.Context, m *MachineFile, client *http.Client, now time.Time, req hubproto.SecretsRequest) (SafeAnswer, error) {
	unavailable := func(err error) (SafeAnswer, error) {
		return SafeAnswer{}, &secrets.Refusal{Reason: secrets.ReasonUnavailable, Err: err}
	}
	host, err := hubproto.DialHost(m.DialURL)
	if err != nil {
		return unavailable(err)
	}
	u, err := url.Parse(m.DialURL)
	if err != nil {
		return unavailable(err)
	}
	switch u.Scheme {
	case "wss":
		u.Scheme = "https"
	case "ws":
		u.Scheme = "http"
	}
	u.Path, u.RawQuery = hubproto.SecretsPath, ""
	body, err := json.Marshal(req)
	if err != nil {
		return unavailable(err)
	}
	auth, err := hubproto.SignSecrets(m.SigningKey(), m.MachineID, now, host, body)
	if err != nil {
		return unavailable(err)
	}
	signed, _ := hubproto.ParseDialHeader(auth)
	ctx, cancel := context.WithTimeout(ctx, safeTimeout)
	defer cancel()
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return unavailable(err)
	}
	hreq.Header.Set("Authorization", auth)
	hreq.Header.Set("Content-Type", "application/json")
	if client == nil {
		client = &http.Client{Timeout: safeTimeout}
	}
	res, err := client.Do(hreq)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return unavailable(fmt.Errorf("could not reach the hub at %s: %w", m.HubURL, err))
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode != http.StatusOK {
		return SafeAnswer{}, refusalFrom(res.StatusCode, raw)
	}
	var ans hubproto.SecretsAnswer
	if err := json.Unmarshal(raw, &ans); err != nil {
		return unavailable(errors.New("the hub gave an answer that is not the safe's"))
	}
	out := SafeAnswer{Names: ans.Names, Person: ans.Person, Handed: ans.Handed, Since: ans.Since, Leases: ans.Leases, Lease: ans.Lease}
	if len(ans.Sealed) > 0 {
		plain, err := hubproto.OpenSecret(m.SealingKey(), m.MachineID, signed.Nonce, ans.Sealed)
		if err != nil {
			return SafeAnswer{}, &secrets.Refusal{Reason: secrets.ReasonFailed, Err: errors.New("the hub's answer does not open with this machine's key")}
		}
		if err := json.Unmarshal(plain, &out.Data); err != nil {
			return SafeAnswer{}, &secrets.Refusal{Reason: secrets.ReasonFailed, Err: errors.New("the hub sealed something that is not the safe's data")}
		}
	}
	return out, nil
}

// safeRoute is POST /secrets/hub on the loopback: the runtime of this machine asks the hub's safe. Only a hub machine
// has a safe there; a refusal comes back with its reason, which the runtime shows as its own.
func (a *Agent) safeRoute(w http.ResponseWriter, r *http.Request) {
	if !tokenMatches(r.Header.Get(a.cfg.LocalTokenHeader), a.localToken) {
		reply(w, 403, map[string]string{"error": "no local agent token (agent.json in the data directory)"})
		return
	}
	m := a.safeMachine()
	if m == nil {
		reply(w, 409, map[string]string{"error": "this machine has no hub that keeps its safe", "reason": secrets.ReasonUnavailable})
		return
	}
	var req hubproto.SecretsRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, hubproto.MaxSecretsBody)).Decode(&req); err != nil {
		reply(w, 400, map[string]string{"error": "not a request of the safe", "reason": secrets.ReasonFailed})
		return
	}
	if says := a.recordRefused(req.Name); says != nil {
		reply(w, 502, map[string]string{"error": says.Text, "reason": secrets.ReasonDenied, "code": says.Code})
		return
	}
	ans, err := RequestSafe(r.Context(), m, nil, time.Now(), req)
	if err != nil {
		reply(w, 502, map[string]string{"error": err.Error(), "reason": secrets.ReasonOf(err), "code": SafeCode(err)})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	reply(w, 200, ans)
}

// recordRefused is this machine's own word on the person's records in the hub (sys/connections, sys/providers), asked
// before anything reaches the hub: the kill switch refuses them, and so does a policy file with keys = false or one that
// cannot be understood (it allows nothing). An observe link is opted in by the operator (AGENT_HUB_SAFE=on) and has no
// policy of its own: only the kill switch counts. The secrets a chat asks for by name are not records and go on.
func (a *Agent) recordRefused(name string) *SafeSays {
	if !strings.HasPrefix(name, "sys/") || a.hub == nil {
		return nil
	}
	switch {
	case a.hub.policy.Disabled():
		return &SafeSays{SafeKillSwitch, "the machine agent is switched off on this machine (the kill switch): it reads and writes no list of the person in the hub"}
	case !a.hub.observe && !a.hub.policy.Current().Keys:
		return &SafeSays{SafePolicy, "this machine's policy (policy.toml) does not allow keys: it reads and writes no list of the person in the hub"}
	}
	return nil
}

// safeMachine is the machine the hub's safe knows this agent by: its own hub machine, or the machine of the observe link
// when the operator opted in with AGENT_HUB_SAFE=on (the closed cluster's machine keeps its secrets at home otherwise).
// nil: there is no hub to keep the safe.
func (a *Agent) safeMachine() *MachineFile {
	switch {
	case a.cfg.Machine != nil:
		return a.cfg.Machine
	case a.cfg.ObserveMachine != nil && a.cfg.ObserveSafe:
		return a.cfg.ObserveMachine
	}
	return nil
}

// SafeOwnFolder is the folder LocalSafe shows the owner's secrets in: secrets.NewRemote(LocalSafe{…}, SafeOwnFolder, dir).
// The hub puts them where it chooses; any other path is a reference.
const SafeOwnFolder = "me"

// LocalSafe is the hub's safe as the runtime sees it, through the machine agent whose agent.json lies in DataDir: a
// secrets.KV whose folder SafeOwnFolder is the owner's secrets, and every other path a reference.
type LocalSafe struct {
	DataDir, TokenHeader string
	HTTP                 *http.Client
}

var _ secrets.KV = LocalSafe{}

func (l LocalSafe) call(req hubproto.SecretsRequest) (SafeAnswer, error) {
	return l.callContext(context.Background(), req)
}

func (l LocalSafe) callContext(ctx context.Context, req hubproto.SecretsRequest) (SafeAnswer, error) {
	status, _, raw, err := callLocalMax(ctx, l.HTTP, l.DataDir, l.TokenHeader, SafeRoute, req, 2*safeTimeout, 16<<20)
	if err != nil {
		return SafeAnswer{}, &secrets.Refusal{Reason: secrets.ReasonUnavailable, Err: fmt.Errorf("the machine agent: %w", err)}
	}
	if status != http.StatusOK {
		var e struct{ Error, Reason, Code string }
		_ = json.Unmarshal(raw, &e)
		if e.Reason == "" {
			e.Reason = secrets.ReasonUnavailable
		}
		if e.Error == "" {
			e.Error = fmt.Sprintf("the machine agent answered %d", status)
		}
		return SafeAnswer{}, &secrets.Refusal{Reason: e.Reason, Err: &SafeSays{e.Code, e.Error}}
	}
	var ans SafeAnswer
	if err := json.Unmarshal(raw, &ans); err != nil {
		return SafeAnswer{}, &secrets.Refusal{Reason: secrets.ReasonFailed, Err: errors.New("the machine agent gave an answer that is not the safe's")}
	}
	return ans, nil
}

// own is the name of the owner's secret at path, when path is one.
func own(path string) (string, bool) {
	name, ok := strings.CutPrefix(path, SafeOwnFolder+"/")
	return name, ok && (!strings.Contains(name, "/") || secrets.ValidAppName(name) || secrets.ValidSysName(name))
}

func notOwn() error {
	return &secrets.Refusal{Reason: secrets.ReasonDenied, Err: errors.New("the hub's safe changes the owner's secrets only")}
}

var _ secrets.Knower = LocalSafe{}

// Who asks the hub whose machine this is. secrets.ErrWhoUnknown: the hub or the agent is of before the question.
func (l LocalSafe) Who(ctx context.Context) (secrets.Owner, error) {
	ans, err := l.callContext(ctx, hubproto.SecretsRequest{Op: hubproto.SecretsWho})
	switch {
	case err != nil && secrets.ReasonOf(err) == secrets.ReasonFailed:
		// A hub of before does not know the operation; one that knows it never fails so.
		return secrets.Owner{}, secrets.ErrWhoUnknown
	case err != nil:
		return secrets.Owner{}, err
	case ans.Person == "":
		// The agent of before drops the answer it does not know.
		return secrets.Owner{}, secrets.ErrWhoUnknown
	}
	return secrets.Owner{Person: ans.Person, Handed: ans.Handed, Since: ans.Since, Leases: ans.Leases}, nil
}

// Read reads a secret of the owner or a reference.
func (l LocalSafe) Read(ctx context.Context, path string) (map[string]string, error) {
	req := hubproto.SecretsRequest{Op: hubproto.SecretsRef, Path: path}
	if name, ok := own(path); ok {
		req = hubproto.SecretsRequest{Op: hubproto.SecretsRead, Name: name, Person: secrets.PersonOf(ctx)}
	}
	ans, err := l.call(req)
	return ans.Data, err
}

func (l LocalSafe) Write(ctx context.Context, path string, data map[string]string) error {
	name, ok := own(path)
	if !ok {
		return notOwn()
	}
	_, err := l.call(hubproto.SecretsRequest{Op: hubproto.SecretsWrite, Name: name, Data: data, Person: secrets.PersonOf(ctx), New: secrets.OnlyNew(ctx)})
	return err
}

func (l LocalSafe) Delete(ctx context.Context, path string) error {
	name, ok := own(path)
	if !ok {
		return notOwn()
	}
	_, err := l.call(hubproto.SecretsRequest{Op: hubproto.SecretsDelete, Name: name, Person: secrets.PersonOf(ctx)})
	return err
}

// List lists the owner's secrets; the hub keeps them in a folder of its choice, so only that folder lists.
func (l LocalSafe) List(_ context.Context, path string) ([]string, error) {
	if strings.Trim(path, "/") != SafeOwnFolder {
		return nil, notOwn()
	}
	ans, err := l.call(hubproto.SecretsRequest{Op: hubproto.SecretsList})
	return ans.Names, err
}

var _ secrets.Leaser = LocalSafe{}

// lease makes one of the three requests about the lease of the owner's secret at path.
func (l LocalSafe) lease(ctx context.Context, path string, req hubproto.SecretsRequest) (SafeAnswer, error) {
	name, ok := own(path)
	if !ok {
		return SafeAnswer{}, notOwn()
	}
	req.Name, req.Person = name, secrets.PersonOf(ctx)
	return l.call(req)
}

// Lease asks the hub for the lease of a secret.
func (l LocalSafe) Lease(ctx context.Context, path, holder string, force bool) (string, error) {
	ans, err := l.lease(ctx, path, hubproto.SecretsRequest{Op: hubproto.SecretsLease, Holder: holder, Force: force})
	return ans.Lease, err
}

// Swap writes a secret under holder's lease.
func (l LocalSafe) Swap(ctx context.Context, path, holder string, data map[string]string) error {
	_, err := l.lease(ctx, path, hubproto.SecretsRequest{Op: hubproto.SecretsSwap, Holder: holder, Data: data})
	return err
}

// Release gives holder's lease up.
func (l LocalSafe) Release(ctx context.Context, path, holder string) error {
	_, err := l.lease(ctx, path, hubproto.SecretsRequest{Op: hubproto.SecretsRelease, Holder: holder})
	return err
}
