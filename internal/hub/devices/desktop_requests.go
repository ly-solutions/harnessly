package devices

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/coder/websocket"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/link"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

const desktopRequestTTL = 10 * time.Minute

var desktopRequestID = regexp.MustCompile(`^[a-z2-7]{20}$`)

var (
	errDevicesOff = httpx.New(http.StatusNotFound, hubproto.DevicesOff, "Устройства выключены на хабе.")
	errOpenMacApp = httpx.New(http.StatusNotFound, "device_not_found", "К аккаунту не привязан ни один Мак. "+pairMacText)
)

// pairMacText is the next step when the account has no Mac: a laptop connected with `harnessly connect` was taken for one.
const pairMacText = "Откройте на нём приложение Harnessly для Mac и войдите в этот хаб под тем же аккаунтом. " +
	"Компьютер, подключённый через harnessly connect (Harnessly Connect), здесь не считается: он даёт чату терминал и файлы, а не экран и приложения."

func desktopRequestWire(d store.DesktopRequest) hubproto.DesktopRequest {
	return hubproto.DesktopRequest{
		RequestID: d.ID, Kind: d.Kind,
		Agent:     hubproto.DevicePermissionAgent{MachineID: d.Machine, ConversationID: d.Conversation},
		StartedAt: d.StartedAt.UnixMilli(), ExpiresAt: d.ExpiresAt.UnixMilli(),
	}
}

func (s *Service) listDesktopRequests(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	if p.Token != nil {
		return httpx.ErrForbidden
	}
	machine, chat := r.URL.Query().Get("machineId"), r.URL.Query().Get("conversationId")
	if machine == "" || chat == "" || len(machine) > 128 || len(chat) > 128 {
		return httpx.Invalid("conversationId", "Укажите чат и его машину")
	}
	return s.writeDesktopRequests(w, r, p.User.ID, machine, chat)
}

func (s *Service) writeDesktopRequests(w http.ResponseWriter, r *http.Request, user, machine, chat string) error {
	requests, err := s.pendingDesktopRequests(r.Context(), user, machine, chat)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"requests": requests})
	return nil
}

func (s *Service) decideDesktopRequest(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	if p.Token != nil || p.User.Email == "" || p.User.Email == "*" {
		return httpx.ErrForbidden
	}
	var in struct {
		Decision string `json:"decision"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || (in.Decision != "allow" && in.Decision != "deny") || dec.Decode(new(any)) != io.EOF {
		return httpx.Invalid("decision", "Укажите allow или deny")
	}
	ctx := r.Context()
	id := r.PathValue("requestId")
	if !desktopRequestID.MatchString(id) {
		return httpx.ErrNotFound
	}
	now := s.d.Now()
	changed := false
	err := s.d.DB.TxRetry(ctx, func(st store.Store) error {
		changed = false
		row, err := st.DesktopRequestByID(ctx, p.User.ID, id)
		if errors.Is(err, store.ErrNotFound) || (err == nil && !now.Before(row.ExpiresAt)) {
			return httpx.ErrNotFound
		}
		if err != nil {
			return err
		}
		if row.Decision == in.Decision {
			return nil
		}
		if row.Decision != "" {
			return httpx.Conflict("desktop_request_decided", "На запрос уже ответили")
		}
		m, err := st.MachineByID(ctx, row.Machine)
		if errors.Is(err, store.ErrNotFound) || (err == nil && (m.CreatedBy != p.User.ID || m.DisabledAt != nil || m.RevokedAt != nil)) {
			return httpx.ErrNotFound
		}
		if err != nil {
			return err
		}
		ok, err := st.DecideDesktopRequest(ctx, row, in.Decision, now)
		if err != nil {
			return err
		}
		if !ok {
			return store.ErrConflict
		}
		changed = row.Kind == hubproto.DesktopEnableDevices && in.Decision == "allow"
		if changed {
			return st.EnablePersonalSwitch(ctx, Switch, p.User, now)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if changed && s.d.SwitchChanged != nil {
		s.d.SwitchChanged()
	}
	state := "denied"
	if in.Decision == "allow" {
		state = "allowed"
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"state": state})
	return nil
}

// desktopAction remembers only the request's routing metadata. The live tool
// call retains its arguments and can dispatch them only after the person opts in.
func (s *Service) desktopAction(ctx context.Context, owner, machine, conversation, kind, callHash string) (store.DesktopRequest, error) {
	now := s.d.Now()
	if s.d.Limiter != nil {
		if ok, _ := s.d.Limiter.Allow("desktop-request:"+owner, 12, time.Minute); !ok {
			return store.DesktopRequest{}, httpx.RateLimited(60)
		}
	}
	var request store.DesktopRequest
	err := s.d.DB.TxRetry(ctx, func(st store.Store) error {
		var err error
		request, err = st.RequestDesktopAction(ctx, store.DesktopRequest{ID: store.NewID(), User: owner,
			Machine: machine, Conversation: conversation, Kind: kind, CallHash: callHash, StartedAt: now, ExpiresAt: now.Add(desktopRequestTTL)})
		return err
	})
	return request, err
}

func (s *Service) waitForDesktopEnable(r *http.Request, u store.User, m store.Machine, in *hubproto.DevicesCall, enabled bool) error {
	start := s.d.Now()
	left := time.UnixMilli(in.DeadlineUnixMS).Sub(start)
	if in.Conversation == "" || len(in.Conversation) > 128 || left <= 0 || left > callTimeout ||
		!validDeviceCallKey(in.IdempotencyKey, in.DeadlineUnixMS) {
		if enabled {
			return nil
		}
		return errDevicesOff
	}
	hash := sha256.Sum256([]byte(in.IdempotencyKey))
	callHash := hex.EncodeToString(hash[:])
	ctx := r.Context()
	if enabled {
		pending, err := s.d.DB.S().DesktopRequestForCall(ctx, u.ID, m.ID, in.Conversation, hubproto.DesktopEnableDevices, callHash)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if pending.Decision != "allow" {
			return errDevicesOff
		}
		if pending.DispatchDevice != "" {
			in.Device = pending.DispatchDevice
		}
		ready, err := s.desktopReady(ctx, u.ID, in)
		if err != nil {
			return err
		}
		if !ready {
			return errOffline
		}
		return s.resumeDesktopCall(ctx, in, pending)
	}
	pending, err := s.desktopAction(ctx, u.ID, m.ID, in.Conversation, hubproto.DesktopEnableDevices, callHash)
	if err != nil {
		return err
	}
	notEnabled := errDevicesOff.With("desktopRequest", desktopRequestWire(pending))
	if pending.CallHash != callHash {
		return notEnabled
	}
	wait, cancel := context.WithTimeout(r.Context(), max(0, left-2*time.Second))
	defer cancel()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		if pending.Decision == "deny" {
			return errDevicesOff
		}
		if pending.Decision == "allow" && s.on(wait, u.Email) {
			notEnabled = errOffline
			if pending.DispatchDevice != "" {
				in.Device = pending.DispatchDevice
			}
			ready, err := s.desktopReady(wait, u.ID, in)
			if err != nil {
				if wait.Err() != nil {
					return notEnabled
				}
				return err
			}
			if ready {
				return s.resumeDesktopCall(r.Context(), in, pending)
			}
		}
		select {
		case <-wait.Done():
			return notEnabled
		case <-tick.C:
			pending, err = s.d.DB.S().DesktopRequestByID(wait, u.ID, pending.ID)
			if err != nil {
				if errors.Is(err, store.ErrNotFound) || wait.Err() != nil {
					return notEnabled
				}
				return err
			}
		}
	}
}

func (s *Service) resumeDesktopCall(ctx context.Context, in *hubproto.DevicesCall, request store.DesktopRequest) error {
	if in.Device != "" && request.DispatchDevice == "" {
		pinned, err := s.d.DB.S().PinDesktopRequestDevice(ctx, request, in.Device)
		if err != nil {
			return err
		}
		in.Device = pinned
	}
	// A repeated initial call derives the same new idempotency key.
	key := sha256.Sum256([]byte("opt-in\x00" + request.ID + "\x00" + in.IdempotencyKey))
	in.IdempotencyKey = strconv.FormatInt(in.DeadlineUnixMS, 10) + ":" + hex.EncodeToString(key[:])
	return nil
}

// The tool link may be reconnecting after the account's switch was enabled.
func (s *Service) desktopReady(ctx context.Context, user string, call *hubproto.DevicesCall) (bool, error) {
	devices, err := s.d.DB.S().UserDevices(ctx, user)
	if err != nil {
		return false, err
	}
	var candidates []store.Device
	for _, device := range devices {
		if device.OS == "macos" {
			candidates = append(candidates, device)
		}
	}
	if call.Device != "" {
		device, found := find(candidates, call.Device)
		if !found {
			return false, errNoDevice
		}
		call.Device = device.ID
		return s.d.Reg.Get(device.ID) != nil, nil
	}
	var online []store.Device
	for _, device := range candidates {
		if s.d.Reg.Get(device.ID) != nil && slices.Contains(advertisedMCPTools(device), call.Tool) {
			online = append(online, device)
		}
	}
	switch len(online) {
	case 0:
		return len(candidates) == 0, nil
	case 1:
		call.Device = online[0].ID
		return true, nil
	default:
		return false, httpx.Invalid("device", "Укажите, какой Mac использовать")
	}
}

func (s *Service) pendingDesktopRequests(ctx context.Context, user, machine, chat string) ([]hubproto.DesktopRequest, error) {
	list, err := s.d.DB.S().PendingDesktopRequests(ctx, user, machine, chat, s.d.Now())
	if err != nil {
		return nil, err
	}
	out := make([]hubproto.DesktopRequest, 0, len(list))
	for _, request := range list {
		out = append(out, desktopRequestWire(request))
	}
	return out, nil
}

// The separate signed feed never registers as a tool link. It can show the
// account's pending approvals while that account has device dispatch off.
func (s *Service) runDesktopRequests(l *link.Link, dev store.Device) {
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	var sent []byte
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		enabled := s.sendDesktopRequests(ctx, l, dev, &sent)
		cancel()
		if enabled {
			return
		}
		select {
		case <-l.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Service) sendDesktopRequests(ctx context.Context, l *link.Link, dev store.Device, sent *[]byte) bool {
	user, err := s.d.DB.S().UserByID(ctx, dev.UserID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && user.DisabledAt != nil) {
		l.Close(websocket.StatusPolicyViolation, "device owner disabled")
		return true
	}
	if err != nil {
		return false
	}
	requests, err := s.pendingDesktopRequests(ctx, dev.UserID, "", "")
	if err != nil {
		return false
	}
	enabled := s.on(ctx, user.Email)
	feed := hubproto.DeviceChatFeed{
		Chats: []hubproto.DesktopChat{}, DesktopRequests: requests, EnableToolLink: enabled,
	}
	wire, _ := json.Marshal(feed)
	if bytes.Equal(wire, *sent) {
		return enabled
	}
	if err := l.CallInto(ctx, hubproto.OpDeviceChatFeed, feed, nil); err != nil {
		return false
	}
	if len(*sent) == 0 {
		s.d.Log.Info("desktop requests feed opened", "device", dev.ID)
	}
	*sent = wire
	return enabled
}
