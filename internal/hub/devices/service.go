// Package devices is the person's desktop shells seen by the hub as devices: a shell links to the hub with
// a key of its own, says which rights the person allowed on it, and the agent of any of the person's machines calls
// its tools (a screenshot, opening a page, reading a file of a chosen folder) while the shell's window is closed.
//
// Every right is the person's choice on the device itself; the hub only shows them and can take them away. A call
// needs the right twice: the hub refuses it without the right, and so does the shell. See docs/hub/devices.md.
package devices

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/link"
	"github.com/ly-solutions/harnessly/internal/hub/ratelimit"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/safego"
)

// Switch is the rollout switch of devices (docs/hub/rollout-switches.md): off for a person, the endpoints answer 404
// and the shell's dial is refused.
const Switch = "hub-devices"

const (
	// maxDevices is how many live devices one person may pair.
	maxDevices = 20
	// callsPerMinute is how many tool calls one machine may make in a minute.
	callsPerMinute = 60
	// computerCallsPerMinute is the same for the computer_* tools: a live session steps about once a second, and a
	// machine keeps up to four of them.
	computerCallsPerMinute = 480
	// callTimeout is how long a tool may take on the device.
	callTimeout = 60 * time.Second
	maxBody     = 64 << 10
)

// Gate is the rollout switches (switches.Store).
type Gate interface {
	On(ctx context.Context, feature, person, machine string) bool
}

// Deps are what the service is built from.
type Deps struct {
	DB      *store.DB
	Dialer  *link.Dialer
	Reg     *link.Registry
	Gate    Gate
	Limiter *ratelimit.Limiter
	// Require wraps an endpoint in the session check (auth.Service.Require).
	Require       func(func(http.ResponseWriter, *http.Request, *auth.Principal) error) httpx.Handler
	Log           *slog.Logger
	Now           func() time.Time
	ChatFeed      func(context.Context, string) (hubproto.DeviceChatFeed, error)
	SwitchChanged func()
	SleepMove     func(http.ResponseWriter, *http.Request, store.User, store.Machine, json.RawMessage) error
}

// Service serves the devices.
type Service struct {
	d         Deps
	requests  *link.Registry
	feedMu    sync.Mutex
	feedWatch map[string]map[*link.Link]chan struct{}
}

// New makes the service.
func New(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	return &Service{d: d, requests: link.NewRegistry(), feedWatch: make(map[string]map[*link.Link]chan struct{})}
}

// Mount registers the endpoints: the shell's link, the person's settings and the agent's calls.
func (s *Service) Mount(mux *http.ServeMux) {
	mux.Handle("GET "+hubproto.DeviceDialPath, s.d.Dialer.ServeDevice(s.d.Reg, link.DeviceHooks{
		Allowed: func(r *http.Request, dev store.Device) bool { return s.onFor(r.Context(), dev.UserID) },
		Event:   s.event,
		Disconnected: func(_ *link.Link, dev store.Device, _ bool) {
			_ = s.d.DB.S().TouchDevice(context.Background(), dev.ID, s.d.Now())
		},
	}))
	mux.Handle("GET "+hubproto.DeviceRequestsDialPath, s.d.Dialer.ServeDevice(s.requests, link.DeviceHooks{
		Allowed: func(r *http.Request, dev store.Device) bool {
			user, err := s.d.DB.S().UserByID(r.Context(), dev.UserID)
			return err == nil && user.DisabledAt == nil && dev.OS == "macos"
		},
		Connected: s.runDesktopRequests,
	}))
	mux.Handle("GET /api/me/desktop-requests", s.d.Require(s.listDesktopRequests))
	mux.Handle("POST /api/me/desktop-requests/{requestId}", s.d.Require(s.decideDesktopRequest))
	mux.Handle("GET /api/me/devices", s.d.Require(s.list))
	mux.Handle("POST /api/me/devices", s.d.Require(s.pair))
	mux.Handle("PATCH /api/me/devices/{id}", s.d.Require(s.change))
	mux.Handle("DELETE /api/me/devices/{id}", s.d.Require(s.revoke))
	mux.Handle("GET /api/me/devices/{id}/permission-requests", s.d.Require(s.permissions))
	mux.Handle("POST /api/me/devices/{id}/permission-requests/{requestId}", s.d.Require(s.decidePermission))
	mux.Handle("POST "+hubproto.DevicesListPath, httpx.Handler(s.agentList))
	mux.Handle("POST "+hubproto.DevicesCallPath, httpx.Handler(s.agentCall))
}

// on says whether devices are on for the person of this address.
func (s *Service) on(ctx context.Context, email string) bool {
	return s.d.Gate != nil && email != "" && s.d.Gate.On(ctx, Switch, strings.ToLower(email), "")
}

func (s *Service) onFor(ctx context.Context, userID string) bool {
	u, err := s.d.DB.S().UserByID(ctx, userID)
	return err == nil && u.DisabledAt == nil && s.on(ctx, u.Email)
}

// Effective is what the hub lets the agent use of a device: what the shell allows, less what the person took away in
// the hub and the shell has not confirmed yet.
func Effective(dev store.Device) hubproto.DeviceGrants {
	var revoked []string
	_ = json.Unmarshal([]byte(dev.RevokedGrants), &revoked)
	return hubproto.ParseDeviceGrants(dev.Grants).Without(revoked)
}

// View is a device as the person's settings show it.
type View struct {
	ID           string                `json:"id"`
	Name         string                `json:"name"`
	OS           string                `json:"os"`
	Arch         string                `json:"arch"`
	ShellVersion string                `json:"shellVersion,omitempty"`
	Online       bool                  `json:"online"`
	Grants       hubproto.DeviceGrants `json:"grants"`
	// Rights is the names of the rights the agent has on the device, in a fixed order; Tools what they open.
	Rights    []string `json:"rights"`
	Tools     []string `json:"tools"`
	Pending   []string `json:"pending,omitempty"`
	CreatedAt string   `json:"createdAt"`
	LastSeen  string   `json:"lastSeenAt"`
}

func (s *Service) view(dev store.Device) View {
	g := Effective(dev)
	var pending []string
	_ = json.Unmarshal([]byte(dev.RevokedGrants), &pending)
	return View{ID: dev.ID, Name: dev.Name, OS: dev.OS, Arch: dev.Arch, ShellVersion: dev.ShellVersion,
		Online: s.d.Reg.Get(dev.ID) != nil, Grants: g, Rights: g.Names(), Tools: effectiveTools(dev, g), Pending: pending,
		CreatedAt: httpx.Time(dev.CreatedAt), LastSeen: httpx.Time(dev.LastSeenAt)}
}

func (s *Service) list(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	if !s.on(r.Context(), p.User.Email) {
		return httpx.ErrNotFound
	}
	ds, err := s.d.DB.S().UserDevices(r.Context(), p.User.ID)
	if err != nil {
		return err
	}
	out := make([]View, 0, len(ds))
	for _, d := range ds {
		out = append(out, s.view(d))
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"devices": out, "grants": hubproto.AllGrants})
	return nil
}

// PairRequest is POST /api/me/devices: the shell's public key and what it says of itself, sent by the hub's page that
// the shell shows (window.harnessly.device.begin), with the person's session.
type PairRequest struct {
	Name      string `json:"name"`
	OS        string `json:"os"`
	Arch      string `json:"arch"`
	PublicKey string `json:"publicKey"`
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	for len(s) > n || !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "")
		if len(s) > n {
			s = s[:n]
		}
	}
	return s
}

func (s *Service) pair(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	if !s.on(r.Context(), p.User.Email) {
		return httpx.ErrNotFound
	}
	if p.Token != nil {
		// A device is paired from the shell's own window with the session, never by a personal token.
		return httpx.ErrForbidden
	}
	var in PairRequest
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	pub, err := base64.StdEncoding.DecodeString(strings.TrimSpace(in.PublicKey))
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return httpx.Invalid("publicKey", "Не ключ устройства")
	}
	publicKey := base64.StdEncoding.EncodeToString(pub)
	retrying := strings.TrimSpace(r.Header.Get("Idempotency-Key")) != ""
	known := func(registered []store.Device) bool {
		if !retrying {
			return false
		}
		for _, device := range registered {
			// UserDevices returns only this principal's unrevoked devices.
			if device.PublicKey == publicKey {
				httpx.WriteJSON(w, http.StatusOK, s.view(device))
				return true
			}
		}
		return false
	}
	ds, err := s.d.DB.S().UserDevices(r.Context(), p.User.ID)
	if err != nil {
		return err
	}
	if known(ds) {
		return nil
	}
	if len(ds) >= maxDevices {
		return httpx.Conflict("too_many_devices", "Устройств уже 20: отключите ненужное")
	}
	name := clip(in.Name, 80)
	if name == "" {
		name = "Компьютер"
	}
	now := s.d.Now()
	dev := store.Device{ID: hubproto.DeviceIDPrefix + store.NewID(), UserID: p.User.ID, Name: name, OS: clip(in.OS, 20),
		Arch: clip(in.Arch, 20), PublicKey: publicKey, Grants: "{}", RevokedGrants: "[]",
		CreatedAt: now, LastSeenAt: now}
	if err := s.d.DB.S().CreateDevice(r.Context(), dev); err != nil {
		if store.IsUnique(err) {
			if retrying {
				existing, loadErr := s.d.DB.S().UserDevices(r.Context(), p.User.ID)
				if loadErr == nil && known(existing) {
					return nil
				}
			}
			return httpx.Conflict("device_known", "Это устройство уже подключено")
		}
		return err
	}
	s.d.Log.Info("device paired", "device", dev.ID, "user", p.User.ID, "os", dev.OS)
	httpx.WriteJSON(w, http.StatusCreated, s.view(dev))
	return nil
}

// own is the person's live device of the path.
func (s *Service) own(r *http.Request, p *auth.Principal) (store.Device, error) {
	if !s.on(r.Context(), p.User.Email) {
		return store.Device{}, httpx.ErrNotFound
	}
	dev, err := s.d.DB.S().DeviceByID(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) || (err == nil && (dev.UserID != p.User.ID || dev.RevokedAt != nil)) {
		return store.Device{}, httpx.ErrNotFound
	}
	return dev, err
}

// ChangeRequest is PATCH /api/me/devices/{id}: a new name, and the rights to take away.
type ChangeRequest struct {
	Name   *string  `json:"name,omitempty"`
	Revoke []string `json:"revoke,omitempty"`
}

func (s *Service) change(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	dev, err := s.own(r, p)
	if err != nil {
		return err
	}
	var in ChangeRequest
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	if in.Name != nil {
		name := clip(*in.Name, 80)
		if name == "" {
			return httpx.Invalid("name", "Пустое имя")
		}
		if err := s.d.DB.S().RenameDevice(r.Context(), dev.ID, name); err != nil {
			return err
		}
		dev.Name = name
	}
	if len(in.Revoke) > 0 {
		for _, grant := range in.Revoke {
			if !slices.Contains(hubproto.AllGrants, grant) {
				return httpx.Invalid("revoke", "Нет такого права: "+grant)
			}
		}
		dev, err = s.updateGrants(r.Context(), dev.ID, func(fresh store.Device) (string, string) {
			pending := []string{}
			_ = json.Unmarshal([]byte(fresh.RevokedGrants), &pending)
			for _, grant := range in.Revoke {
				if !slices.Contains(pending, grant) {
					pending = append(pending, grant)
				}
			}
			return fresh.Grants, jsonOf(pending)
		})
		if err != nil {
			return err
		}
		s.d.Log.Info("device rights revoked", "device", dev.ID, "grants", in.Revoke)
		// If offline, the pending revoke is delivered on the device's next hello.
		if l := s.d.Reg.Get(dev.ID); l != nil {
			dev = s.deliverRevoke(r.Context(), l, dev)
		}
	}
	httpx.WriteJSON(w, http.StatusOK, s.view(dev))
	return nil
}

func (s *Service) revoke(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	dev, err := s.own(r, p)
	if err != nil {
		return err
	}
	if err := s.d.DB.S().RevokeDevice(r.Context(), dev.ID, s.d.Now()); err != nil {
		return err
	}
	s.d.Reg.Revoke(dev.ID)
	s.requests.Revoke(dev.ID)
	s.d.Log.Info("device revoked", "device", dev.ID, "user", p.User.ID)
	httpx.NoContent(w)
	return nil
}

func jsonOf(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func (s *Service) updateGrants(ctx context.Context, id string, mutate func(store.Device) (string, string)) (store.Device, error) {
	for attempt := 0; attempt < 8; attempt++ {
		current, err := s.d.DB.S().DeviceByID(ctx, id)
		if err != nil {
			return store.Device{}, err
		}
		if current.RevokedAt != nil {
			return store.Device{}, httpx.ErrNotFound
		}
		grants, revoked := mutate(current)
		if grants == current.Grants && revoked == current.RevokedGrants {
			return current, nil
		}
		ok, err := s.d.DB.S().CompareDeviceGrantState(ctx, current, grants, revoked)
		if err != nil {
			return store.Device{}, err
		}
		if ok {
			current.Grants, current.RevokedGrants = grants, revoked
			return current, nil
		}
	}
	return store.Device{}, httpx.Conflict("device_grants_changed", "Доступы устройства изменились, повторите действие")
}

// deliverRevoke tells the shell the rights taken away in the hub; once it confirms, they are no longer pending and
// the device's rights are what the shell answered.
func (s *Service) deliverRevoke(ctx context.Context, l *link.Link, dev store.Device) store.Device {
	var pending []string
	_ = json.Unmarshal([]byte(dev.RevokedGrants), &pending)
	if len(pending) == 0 {
		return dev
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var left hubproto.DeviceGrantsEvent
	if err := l.CallInto(ctx, hubproto.OpDeviceRevoke, hubproto.DeviceRevoke{Grants: pending}, &left); err != nil {
		s.d.Log.Info("device revoke not delivered", "device", dev.ID, "err", err)
		return dev
	}
	for _, grant := range pending {
		if left.Grants.Has(grant) {
			return dev
		}
	}
	saved, err := s.updateGrants(context.Background(), dev.ID, func(fresh store.Device) (string, string) {
		stillPending := []string{}
		_ = json.Unmarshal([]byte(fresh.RevokedGrants), &stillPending)
		stillPending = slices.DeleteFunc(stillPending, func(grant string) bool { return slices.Contains(pending, grant) })
		// An acknowledgement can remove permissions. It cannot grant something that
		// a more recent native report has already taken away.
		return jsonOf(hubproto.ParseDeviceGrants(fresh.Grants).Without(pending)), jsonOf(stillPending)
	})
	if err != nil {
		s.d.Log.Warn("device grants not saved", "device", dev.ID, "err", err)
		return dev
	}
	return saved
}

func (s *Service) event(l *link.Link, dev store.Device, ev link.Event) {
	ctx := context.Background()
	switch ev.Name {
	case hubproto.EventDeviceHello:
		var h hubproto.DeviceHello
		if json.Unmarshal(ev.Raw, &h) != nil {
			return
		}
		fresh, err := s.d.DB.S().DeviceByID(ctx, dev.ID)
		if err != nil {
			return
		}
		if err := s.d.DB.S().UpdateDeviceHello(ctx, dev.ID, clip(h.ShellVersion, 40), jsonOf(h.Grants.Clean()), s.d.Now()); err != nil {
			s.d.Log.Warn("device hello not saved", "device", dev.ID, "err", err)
			return
		}
		// The rights taken away while the shell was off: told after its hello is saved, so that the hello (what the
		// shell allowed before it heard) cannot bring them back.
		if fresh.RevokedGrants != "[]" && fresh.RevokedGrants != "" {
			fresh.Grants = jsonOf(h.Grants.Clean())
			safego.Go("device revoke", func() { s.deliverRevoke(context.Background(), l, fresh) })
		}
		if h.ChatFeed {
			s.startChatFeed(l, dev)
		}
		if h.MCP {
			s.initializeMCP(l, dev)
		} else if err := s.d.DB.S().UpdateDeviceMCPTools(ctx, dev.ID, ""); err != nil {
			s.d.Log.Warn("device MCP tools not cleared", "device", dev.ID, "err", err)
		}
	case hubproto.EventDeviceMCP:
		var frame hubproto.DeviceMCP
		if json.Unmarshal(ev.Raw, &frame) == nil && frame.Message.JSONRPC == "2.0" &&
			frame.Message.ID == "" && frame.Message.Method == hubproto.DeviceMCPToolsChanged {
			s.refreshMCPTools(l, dev)
		}
	case hubproto.EventDeviceGrants:
		var g hubproto.DeviceGrantsEvent
		if json.Unmarshal(ev.Raw, &g) != nil {
			return
		}
		if err := s.d.DB.S().ReportDeviceGrants(ctx, dev.ID, jsonOf(g.Grants.Clean())); err != nil {
			s.d.Log.Warn("device grants not saved", "device", dev.ID, "err", err)
		}
	}
}

// person is the person whose devices a machine's agent may reach: the one who linked the machine, while active.
func (s *Service) person(ctx context.Context, m store.Machine) (store.User, bool) {
	if m.CreatedBy == "" {
		return store.User{}, false
	}
	u, err := s.d.DB.S().UserByID(ctx, m.CreatedBy)
	if err != nil || u.DisabledAt != nil {
		return store.User{}, false
	}
	return u, true
}

func (s *Service) agentList(w http.ResponseWriter, r *http.Request) error {
	m, err := s.d.Dialer.AdmitDevices(r)
	if err != nil {
		return err
	}
	u, ok := s.person(r.Context(), m)
	if !ok {
		return httpx.ErrNotFound
	}
	if !s.on(r.Context(), u.Email) {
		return errDevicesOff
	}
	ds, err := s.d.DB.S().UserDevices(r.Context(), u.ID)
	if err != nil {
		return err
	}
	out := hubproto.DevicesAnswer{Devices: []hubproto.DeviceInfo{}}
	for _, d := range ds {
		g := Effective(d)
		out.Devices = append(out.Devices, hubproto.DeviceInfo{ID: d.ID, Name: d.Name, OS: d.OS, Arch: d.Arch,
			Online: s.d.Reg.Get(d.ID) != nil, Grants: g, Tools: effectiveTools(d, g),
			Executor: g.Has(hubproto.GrantFiles) && slices.Contains(advertisedMCPTools(d), hubproto.DeviceExecTransport), LastSeen: d.LastSeenAt.Unix()})
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

var (
	errNoDevice    = httpx.New(http.StatusNotFound, "device_not_found", "Нет такого устройства")
	errNoPaired    = httpx.New(http.StatusNotFound, "device_not_found", "К аккаунту не привязан ни один Мак. "+pairMacText)
	errOffline     = httpx.New(http.StatusBadGateway, "device_offline", "Устройство не на связи: приложение не запущено или компьютер спит")
	errNoGrant     = httpx.New(http.StatusForbidden, "grant_missing", "Это право на устройстве не выдано")
	errUnknownTool = httpx.New(http.StatusBadRequest, "unknown_tool", "Нет такого инструмента устройства")
)

// find is the person's device by its id or its name.
func find(ds []store.Device, ref string) (store.Device, bool) {
	ref = strings.TrimSpace(ref)
	for _, d := range ds {
		if d.ID == ref {
			return d, true
		}
	}
	var hit []store.Device
	for _, d := range ds {
		if strings.EqualFold(d.Name, ref) {
			hit = append(hit, d)
		}
	}
	if len(hit) == 1 {
		return hit[0], true
	}
	if ref == "" && len(ds) == 1 {
		return ds[0], true
	}
	return store.Device{}, false
}

func (s *Service) agentCall(w http.ResponseWriter, r *http.Request) error {
	m, err := s.d.Dialer.AdmitDevices(r)
	if err != nil {
		return err
	}
	u, ok := s.person(r.Context(), m)
	if !ok {
		return httpx.ErrNotFound
	}
	var in hubproto.DevicesCall
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&in); err != nil {
		return httpx.Invalid("call", "Не вызов инструмента")
	}
	enabled := s.on(r.Context(), u.Email)
	mcpGrant := hubproto.DeviceMCPGrant(in.Tool)
	if !enabled && (mcpGrant == "" || !in.MacOnly) {
		return errDevicesOff
	}
	if in.Tool == hubproto.DeviceSleepMove {
		if s.d.SleepMove == nil {
			return httpx.ErrNotFound
		}
		if s.d.Limiter != nil {
			if allowed, _ := s.d.Limiter.Allow("desktop-sleep:"+m.ID, 10, time.Minute); !allowed {
				return httpx.RateLimited(60)
			}
		}
		return s.d.SleepMove(w, r, u, m, in.Params)
	}
	grant := hubproto.DeviceTools[in.Tool]
	executor := in.Tool == hubproto.DeviceExecTransport
	if executor {
		grant = hubproto.GrantFiles
	}
	if mcpGrant != "" {
		grant = mcpGrant
	}
	if grant == "" {
		return errUnknownTool
	}
	if s.d.Limiter != nil && !executor {
		key, limit := "devices:"+m.ID, callsPerMinute
		if hubproto.AnyOSDeviceTool(in.Tool) {
			key, limit = "devices-computer:"+m.ID, computerCallsPerMinute
		}
		if ok, _ := s.d.Limiter.Allow(key, limit, time.Minute); !ok {
			return httpx.RateLimited(60)
		}
	}
	if in.MacOnly && mcpGrant != "" {
		if err := s.waitForDesktopEnable(r, u, m, &in, enabled); err != nil {
			return err
		}
		if !enabled {
			machine, err := s.d.DB.S().MachineByID(r.Context(), m.ID)
			if err != nil || machine.DisabledAt != nil || machine.RevokedAt != nil || machine.CreatedBy != u.ID ||
				!s.onFor(r.Context(), u.ID) {
				return httpx.ErrNotFound
			}
		}
	}
	ds, err := s.d.DB.S().UserDevices(r.Context(), u.ID)
	if err != nil {
		return err
	}
	if in.MacOnly {
		ds = slices.DeleteFunc(ds, func(dev store.Device) bool {
			return dev.OS != "macos" && !hubproto.AnyOSDeviceTool(in.Tool)
		})
	}
	if in.MacOnly && mcpGrant != "" && len(ds) == 0 && in.Conversation != "" && len(in.Conversation) <= 128 &&
		validDeviceCallKey(in.IdempotencyKey, in.DeadlineUnixMS) && s.d.Now().Before(time.UnixMilli(in.DeadlineUnixMS)) {
		pending, err := s.desktopAction(r.Context(), u.ID, m.ID, in.Conversation, hubproto.DesktopOpenMacApp, "")
		if err != nil {
			return err
		}
		if pending.Decision == "" {
			return errOpenMacApp.With("desktopRequest", desktopRequestWire(pending))
		}
		return errOpenMacApp
	}
	dev, ok := find(ds, in.Device)
	if !ok && len(ds) == 0 {
		return errNoPaired
	}
	if !ok {
		return errNoDevice
	}
	grants := Effective(dev)
	if mcpGrant != "" && !allowedMCPTool(grants, in.Tool) && !canAskPermission(dev, mcpGrant) {
		return httpx.New(http.StatusForbidden, hubproto.DeviceNeedsPermission, "This device has not granted the requested access")
	}
	if mcpGrant == "" && !grants.Has(grant) {
		return errNoGrant
	}
	ctx, cancel := context.WithTimeout(r.Context(), callTimeout)
	defer cancel()
	l := s.d.Reg.Get(dev.ID)
	if l == nil {
		if mcpGrant != "" || executor {
			return httpx.New(http.StatusServiceUnavailable, hubproto.DeviceUIUnavailable, "The device is offline")
		}
		return errOffline
	}
	if executor {
		return s.callExecutor(w, r, dev, l, in)
	}
	if mcpGrant != "" {
		return s.callMCP(w, r, dev, l, in, m.ID)
	}
	if dev.MCPTools != "" {
		return errUnknownTool
	}
	raw, err := l.Call(ctx, hubproto.OpDeviceCall, hubproto.DeviceCall{Tool: in.Tool, Params: in.Params, By: m.Name})
	s.d.Log.Info("device tool", "device", dev.ID, "machine", m.ID, "tool", in.Tool, "err", err)
	if err != nil {
		var ae *hubproto.Error
		switch {
		case errors.As(err, &ae) && ae.Code == hubproto.CodePolicyDenied:
			return httpx.New(http.StatusForbidden, "grant_missing", ae.Text)
		case errors.As(err, &ae) && (ae.Code == hubproto.CodeInvalid || ae.Code == hubproto.CodeNotFound):
			return httpx.New(http.StatusBadRequest, "device_refused", ae.Text)
		case errors.As(err, &ae):
			return httpx.New(http.StatusBadGateway, "device_failed", ae.Text)
		case errors.Is(err, context.DeadlineExceeded):
			return httpx.New(http.StatusGatewayTimeout, "device_timeout", "Устройство не ответило вовремя")
		}
		return errOffline
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, hubproto.DevicesCallAnswer{Device: dev.ID, Tool: in.Tool, Result: raw})
	return nil
}
