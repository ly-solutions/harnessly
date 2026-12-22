package proxy

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/features"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/safego"
)

// A chat moves between two machines of one person (flag runtime.fleet). The move itself is the runtime's own
// (internal/chatmove: describe, preflight, export, import, hold, seal); the hub is the cluster's gateway for
// it. It checks the person's access to both machines, makes a one-time key for the operation (the machines share no
// secret, and the hub does not read the bundle), and drives the steps through the agent tunnels. The answers have the
// shape the page of the chat already reads (web/app/next/features/chat-move).

const (
	moveStepTimeout = 130 * time.Second
	moveProbeTime   = 15 * time.Second
	moveMaxAnswer   = 64 << 20
	moveSealTries   = 3
	moveSealPause   = time.Second
)

var movePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// moveFail is a refusal in the words the person reads: {error, code} is what the page's MoveError takes.
type moveFail struct {
	Status int
	Code   string
	Text   string
	Checks any
	// refused: the runtime itself said no, so the step did not happen. Without it nobody knows whether it did.
	refused bool
}

func (f *moveFail) Error() string { return f.Code }

func writeMoveFail(w http.ResponseWriter, f *moveFail) {
	body := map[string]any{"error": f.Text, "code": f.Code}
	if f.Checks != nil {
		body["checks"] = f.Checks
	}
	httpx.WriteJSON(w, f.Status, body)
}

var (
	failOff     = &moveFail{Status: http.StatusNotFound, Code: "not_enabled", Text: "Перенос чатов между машинами не включён"}
	failNoSrc   = &moveFail{Status: http.StatusNotFound, Code: "not_found", Text: "Чат или машина не найдены"}
	failBadReq  = &moveFail{Status: http.StatusBadRequest, Code: "bad_request", Text: "Неверный запрос на перенос"}
	failSameVM  = &moveFail{Status: http.StatusBadRequest, Code: "same_machine", Text: "Чат уже на этой машине: выберите другую"}
	failRunning = &moveFail{Status: http.StatusConflict, Code: "move_running", Text: "Этот перенос ещё идёт: подождите минуту и попробуйте ещё раз"}
	failNoRight = &moveFail{Status: http.StatusForbidden, Code: "no_access", Text: "У вас нет доступа к выбранной машине"}
)

// moveSide is a machine of a move: admitted for the person, in an organization that has the flag on.
type moveSide struct {
	m  store.Machine
	sp store.Space
}

func (s *Service) moveAdmit(ctx context.Context, userID, id string, none *moveFail) (moveSide, *moveFail) {
	if !machineID.MatchString(id) {
		return moveSide{}, none
	}
	m, err := s.admit(ctx, userID, id)
	if err != nil {
		var he *httpx.Error
		if errors.As(err, &he) && he.Status >= 500 || !errors.As(err, &he) {
			s.log.Error("chat move: access check failed", "error", err)
			return moveSide{}, &moveFail{Status: http.StatusInternalServerError, Code: "internal", Text: "Не удалось проверить доступ к машине"}
		}
		return moveSide{}, none
	}
	sp, err := s.db.S().SpaceByID(ctx, m.SpaceID)
	if err != nil || !s.fleetOn(ctx, sp) {
		return moveSide{}, none
	}
	return moveSide{m: m, sp: sp}, nil
}

// moveCall is one step of a runtime's move. A refusal of the runtime comes back as it is (its words are the person's);
// a machine that is away or does not answer gets the hub's own.
func (s *Service) moveCall(ctx context.Context, u store.User, m store.Machine, step string, in, out any) *moveFail {
	if s.reg.Get(m.ID) == nil {
		return offlineFail(m)
	}
	g, err := s.grant(ctx, u, m)
	if err != nil {
		return s.moveDown(m, err)
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return failBadReq
	}
	ctx, cancel := context.WithTimeout(ctx, moveStepTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://runtime/api/v2/move/"+step, bytes.NewReader(raw))
	if err != nil {
		return failBadReq
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Cookie", runtimeCookie(g))
	res, err := (&http.Client{Transport: s.transport(m.ID), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	if err != nil {
		return s.moveDown(m, err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, moveMaxAnswer+1))
	if err != nil || len(body) > moveMaxAnswer {
		return s.moveDown(m, errors.New("answer unreadable"))
	}
	if res.StatusCode == http.StatusUnauthorized {
		s.dropGrant(u.ID, m.ID)
	}
	if res.StatusCode != http.StatusOK {
		var r struct {
			Code    string `json:"code"`
			Message string `json:"message"`
			Checks  any    `json:"checks"`
		}
		if json.Unmarshal(body, &r) != nil || r.Code == "" {
			return &moveFail{Status: http.StatusBadGateway, Code: "machine_error",
				Text: "Машина «" + m.Name + "» не умеет переносить чаты: обновите на ней harnessly"}
		}
		return &moveFail{Status: res.StatusCode, Code: r.Code, Text: r.Message, Checks: r.Checks, refused: true}
	}
	if out != nil && json.Unmarshal(body, out) != nil {
		return s.moveDown(m, errors.New("answer is not json"))
	}
	return nil
}

func offlineFail(m store.Machine) *moveFail {
	return &moveFail{Status: http.StatusConflict, Code: "machine_offline",
		Text: "Машина «" + m.Name + "» сейчас не на связи: включите её и попробуйте ещё раз"}
}

func (s *Service) moveDown(m store.Machine, err error) *moveFail {
	if errors.Is(err, errOffline) || s.reg.Get(m.ID) == nil {
		return offlineFail(m)
	}
	s.log.Info("chat move: machine did not answer", "machine", m.ID, "error", err)
	return &moveFail{Status: http.StatusBadGateway, Code: "machine_error", Text: "Машина «" + m.Name + "» не отвечает: попробуйте ещё раз через минуту"}
}

// serveMove answers /api/v2/chat-move/… for a person already signed in.
func (s *Service) serveMove(w http.ResponseWriter, r *http.Request, u store.User) {
	switch path := strings.TrimSuffix(r.URL.Path, "/"); {
	case path == "/api/v2/chat-move/status" && r.Method == http.MethodGet:
		s.moveStatus(w, r, u)
	case path == "/api/v2/chat-move/targets" && r.Method == http.MethodGet:
		s.moveTargets(w, r, u)
	case path == "/api/v2/chat-move" && r.Method == http.MethodPost:
		s.moveRun(w, r, u)
	default:
		httpx.WriteError(w, r, httpx.ErrNotFound)
	}
}

type movedAt struct {
	ToMachine string `json:"toMachine"`
	ToName    string `json:"toName"`
	ToConv    string `json:"toConv"`
	At        *int64 `json:"at"`
}

// moveStatus says whether a chat can be moved from its machine and where it already went. The source runtime remembers
// that, so the hub keeps nothing: a machine that is away or old answers «off», the menu then offers nothing.
func (s *Service) moveStatus(w http.ResponseWriter, r *http.Request, u store.User) {
	q := r.URL.Query()
	src, fail := s.moveAdmit(r.Context(), u.ID, q.Get("machine"), failOff)
	if fail != nil {
		writeMoveFail(w, fail)
		return
	}
	conv := q.Get("conv")
	if conv != "" && !movePattern.MatchString(conv) {
		writeMoveFail(w, failBadReq)
		return
	}
	if conv == "" {
		// The list of chats asks about the machine alone (which rows get «Перенести на машину»): no chat, nothing moved.
		on := s.reg.Get(src.m.ID) != nil || s.resumeFrom(r.Context(), u, src)
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"enabled": on, "moved": nil})
		return
	}
	if s.reg.Get(src.m.ID) == nil {
		// A machine that is off remembers nothing, but its chat can still go on from the snapshot: the menu is
		// offered where the person could continue it at all, the targets then say where.
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"enabled": s.resumeFrom(r.Context(), u, src), "moved": nil, "offline": true})
		return
	}
	var st struct {
		Moved *struct {
			MachineID      string `json:"machineId"`
			Name           string `json:"name"`
			ConversationID string `json:"conversationId"`
		} `json:"moved"`
	}
	ctx, cancel := context.WithTimeout(r.Context(), moveProbeTime)
	defer cancel()
	if s.moveCall(ctx, u, src.m, "status", map[string]string{"conversationId": conv}, &st) != nil {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"enabled": false, "moved": nil})
		return
	}
	var moved *movedAt
	if st.Moved != nil {
		moved = &movedAt{ToMachine: st.Moved.MachineID, ToName: st.Moved.Name, ToConv: st.Moved.ConversationID}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"enabled": true, "moved": moved})
}

type targetAgent struct {
	Provider string `json:"provider"`
	Profile  string `json:"profile"`
	Short    string `json:"short"`
	Models   any    `json:"models"`
}

type moveTarget struct {
	MachineID   string        `json:"machineId"`
	Name        string        `json:"name"`
	OrgName     string        `json:"orgName"`
	Online      bool          `json:"online"`
	OK          bool          `json:"ok"`
	Code        string        `json:"code,omitempty"`
	Checks      any           `json:"checks"`
	FilesOK     bool          `json:"filesOk"`
	ChangesOK   bool          `json:"changesOk,omitempty"`
	NeedsBundle bool          `json:"needsBundle,omitempty"`
	SleepTarget bool          `json:"sleepTarget,omitempty"`
	Agents      []targetAgent `json:"agents"`
	NativeCodex bool          `json:"nativeCodex,omitempty"`
}

// moveTargets is where a chat can go: every other machine of the person, with its organization, and what it can take.
func (s *Service) moveTargets(w http.ResponseWriter, r *http.Request, u store.User) {
	q := r.URL.Query()
	src, fail := s.moveAdmit(r.Context(), u.ID, q.Get("machine"), failOff)
	if fail != nil {
		writeMoveFail(w, fail)
		return
	}
	conv := q.Get("conv")
	if !movePattern.MatchString(conv) {
		writeMoveFail(w, failBadReq)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), moveProbeTime)
	defer cancel()
	if s.reg.Get(src.m.ID) == nil {
		s.moveResumeTargets(ctx, w, r, u, src)
		return
	}
	var d struct {
		Project            *json.RawMessage `json:"project"`
		Clean              bool             `json:"clean"`
		Busy               bool             `json:"busy"`
		HasHistory         bool             `json:"hasHistory"`
		SupportsChanges    bool             `json:"supportsChanges"`
		SupportsSleepMoves bool             `json:"supportsSleepMoves"`
		SupportsCodexMove  bool             `json:"supportsCodexMove"`
	}
	if fail := s.moveCall(ctx, u, src.m, "describe", map[string]string{"conversationId": conv}, &d); fail != nil {
		writeMoveFail(w, fail)
		return
	}
	source := map[string]any{"ok": true, "project": d.Project != nil, "dirty": !d.Clean, "busy": d.Busy,
		"sleepMove": d.SupportsSleepMoves && d.Project != nil && src.m.CreatedBy == u.ID && src.m.OS == "darwin" && src.m.Via == string(hubproto.ViaLocal)}
	switch {
	case d.Busy:
		source["ok"], source["code"] = false, "agent_working"
	case !d.HasHistory:
		source["ok"], source["code"] = false, "no_history"
	}
	list, err := s.fleet(ctx, u.ID, false)
	if err != nil {
		if errors.Is(err, errFleetOff) {
			writeMoveFail(w, failOff)
			return
		}
		s.fail(w, r, err)
		return
	}
	var rest []FleetMachine
	for _, f := range list {
		if f.ID != src.m.ID {
			rest = append(rest, f)
		}
	}
	targets := make([]moveTarget, len(rest))
	var wg sync.WaitGroup
	for i, f := range rest {
		wg.Add(1)
		safego.Go("proxy moveTargets", func() {
			defer wg.Done()
			targets[i] = s.probeTarget(ctx, u, f, d.Project, d.SupportsChanges)
			targets[i].NativeCodex = targets[i].NativeCodex && d.SupportsCodexMove
		})
	}
	wg.Wait()
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"source": source, "targets": targets})
}

// moveResumeTargets is where the chat of a machine that is off can go on from its snapshot (flag chat.resume,
// HRN-1115): the person's own machines that are up and for which resumeOn would say yes. The source is not asked (it
// does not answer), so its fields are only what is known: nothing about its folder. A source the snapshot is not the
// person's, or without the flag, is refused as it always was.
func (s *Service) moveResumeTargets(ctx context.Context, w http.ResponseWriter, r *http.Request, u store.User, src moveSide) {
	if !s.resumeFrom(ctx, u, src) {
		writeMoveFail(w, offlineFail(src.m))
		return
	}
	list, err := s.fleet(ctx, u.ID, false)
	if err != nil {
		if errors.Is(err, errFleetOff) {
			writeMoveFail(w, failOff)
			return
		}
		s.fail(w, r, err)
		return
	}
	var rest []moveSide
	var names []FleetMachine
	for _, f := range list {
		if f.ID == src.m.ID || !f.Online {
			continue
		}
		dst, fail := s.moveAdmit(ctx, u.ID, f.ID, failNoRight)
		if fail != nil || !s.resumeOn(ctx, u, src, dst) {
			continue
		}
		rest, names = append(rest, dst), append(names, f)
	}
	targets := make([]moveTarget, len(rest))
	var wg sync.WaitGroup
	for i := range rest {
		wg.Add(1)
		go func() {
			defer wg.Done()
			targets[i] = s.probeTarget(ctx, u, names[i], nil, false)
		}()
	}
	wg.Wait()
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"source":  map[string]any{"ok": true, "project": false, "dirty": false, "busy": false, "offline": true, "fromSnapshot": true},
		"targets": targets,
	})
}

// probeTarget asks a machine of the fleet what it would need to take the chat.
func (s *Service) probeTarget(ctx context.Context, u store.User, f FleetMachine, project *json.RawMessage, supportsChanges bool) moveTarget {
	t := moveTarget{MachineID: f.ID, Name: f.Name, OrgName: f.OrgName, Online: f.Online, Checks: []any{}, Agents: []targetAgent{}}
	if !f.Online {
		t.Code = "machine_offline"
		return t
	}
	m, err := s.db.S().MachineByID(ctx, f.ID)
	if err != nil {
		t.Code = "machine_error"
		return t
	}
	t.SleepTarget = m.CreatedBy == u.ID && m.OS != "darwin"
	var p struct {
		Checks            any           `json:"checks"`
		FilesOK           bool          `json:"filesOk"`
		SupportsChanges   bool          `json:"supportsChanges"`
		NeedsBundle       bool          `json:"needsBundle"`
		Agents            []targetAgent `json:"agents"`
		SupportsCodexMove bool          `json:"supportsCodexMove"`
	}
	if fail := s.moveCall(ctx, u, m, "preflight", map[string]any{"project": project, "withChanges": supportsChanges}, &p); fail != nil {
		t.Online, t.Code = fail.Code != "machine_offline" && t.Online, fail.Code
		return t
	}
	if p.Checks != nil {
		t.Checks = p.Checks
	}
	t.FilesOK = p.FilesOK
	t.NativeCodex = p.SupportsCodexMove
	t.ChangesOK = supportsChanges && p.SupportsChanges && p.FilesOK
	t.NeedsBundle = t.ChangesOK && p.NeedsBundle
	if p.Agents != nil {
		t.Agents = p.Agents
	}
	t.OK = len(t.Agents) > 0
	if !t.OK {
		t.Code = "agent_unavailable"
	}
	return t
}

type moveRequest struct {
	OpID            string `json:"opId"`
	MachineID       string `json:"machineId"`
	ConvID          string `json:"convId"`
	TargetMachineID string `json:"targetMachineId"`
	Provider        string `json:"provider"`
	Profile         string `json:"profile"`
	Model           struct {
		ID     string `json:"id"`
		Effort string `json:"effort"`
	} `json:"model"`
	WithoutFiles bool `json:"withoutFiles"`
	WithChanges  bool `json:"withChanges,omitempty"`
	NativeCodex  bool `json:"nativeCodex,omitempty"`
}

// moveRun carries the chat. The source stays what it was until the target has the chat: whatever fails before the last
// step leaves the source active and the target clean.
func (s *Service) moveRun(w http.ResponseWriter, r *http.Request, u store.User) {
	var req moveRequest
	if httpx.Decode(r, &req) != nil || !movePattern.MatchString(req.OpID) || !movePattern.MatchString(req.ConvID) ||
		req.Provider == "" || req.Model.ID == "" {
		writeMoveFail(w, failBadReq)
		return
	}
	s.moveRunRequest(w, r, u, req, false)
}

// MoveBeforeSleep is reached from a registered Mac only, through the signed
// agent device route. It uses the online two-phase transfer, so a failed move
// leaves the source able to continue and never starts a second chat from stale data.
func (s *Service) MoveBeforeSleep(w http.ResponseWriter, r *http.Request, u store.User, source store.Machine, raw json.RawMessage) error {
	var change hubproto.DesktopSleepMoveRequest
	if json.Unmarshal(raw, &change) != nil || !movePattern.MatchString(change.OperationID) ||
		!movePattern.MatchString(change.Chat) || change.Model.ID == "" ||
		(change.Provider != "codex" && change.Provider != "claude") {
		return httpx.Invalid("move", "Некорректная попытка переноса при сне")
	}
	if source.CreatedBy != u.ID || source.Via != string(hubproto.ViaLocal) || source.OS != "darwin" {
		return httpx.ErrForbidden
	}
	var req moveRequest
	req.OpID, req.ConvID, req.MachineID, req.TargetMachineID = change.OperationID, change.Chat, source.ID, change.Target
	req.Provider, req.Profile, req.Model.ID, req.Model.Effort = change.Provider, change.Profile, change.Model.ID, change.Model.Effort
	req.WithChanges = true
	s.moveRunRequest(w, r, u, req, true)
	return nil
}

func (s *Service) moveRunRequest(w http.ResponseWriter, r *http.Request, u store.User, req moveRequest, sleep bool) {
	if req.MachineID == req.TargetMachineID {
		writeMoveFail(w, failSameVM)
		return
	}
	src, fail := s.moveAdmit(r.Context(), u.ID, req.MachineID, failNoSrc)
	if fail != nil {
		writeMoveFail(w, fail)
		return
	}
	dst, fail := s.moveAdmit(r.Context(), u.ID, req.TargetMachineID, failNoRight)
	if fail != nil {
		writeMoveFail(w, fail)
		return
	}
	if sleep && (dst.m.CreatedBy != u.ID || dst.m.OS == "darwin") {
		writeMoveFail(w, failNoRight)
		return
	}
	// One run of an operation at a time: a repeat finds the chat the first run made, whose undo would then delete it.
	op := u.ID + " " + req.OpID
	if _, running := s.moves.LoadOrStore(op, true); running {
		writeMoveFail(w, failRunning)
		return
	}
	defer s.moves.Delete(op)
	ctx := r.Context()
	if s.reg.Get(dst.m.ID) == nil {
		writeMoveFail(w, offlineFail(dst.m))
		return
	}
	if s.reg.Get(src.m.ID) == nil {
		if !sleep && s.resumeOn(ctx, u, src, dst) {
			s.moveResume(w, r, u, src, dst, req)
			return
		}
		writeMoveFail(w, offlineFail(src.m))
		return
	}
	if sleep && req.Provider == "codex" && req.Profile == "" {
		var supported struct {
			NativeCodex bool `json:"supportsCodexMove"`
		}
		if fail := s.moveCall(ctx, u, dst.m, "preflight", map[string]any{}, &supported); fail == nil {
			req.NativeCodex = supported.NativeCodex
		}
	}
	// The machines share no secret: the operation has a key of its own, made here and given to both ends.
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		writeMoveFail(w, &moveFail{Status: http.StatusInternalServerError, Code: "internal", Text: "Не удалось начать перенос"})
		return
	}
	key := base64.StdEncoding.EncodeToString(k)

	var exp struct {
		BundleEnc json.RawMessage `json:"bundleEnc"`
		Fence     string          `json:"fence"`
	}
	if fail := s.moveCall(ctx, u, src.m, "export", map[string]any{
		"opId": req.OpID, "conversationId": req.ConvID, "withoutFiles": req.WithoutFiles,
		"withChanges": req.WithChanges && !req.WithoutFiles, "key": key,
		"nativeCodex": req.NativeCodex && !req.WithoutFiles && req.Provider == "codex" && req.Profile == "",
	}, &exp); fail != nil {
		writeMoveFail(w, fail)
		return
	}
	discard := func() {
		// As long as an import may take: the runtime discards only after an import of the operation that still runs.
		bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), moveStepTimeout)
		defer cancel()
		_ = s.moveCall(bg, u, dst.m, "discard", map[string]string{"opId": req.OpID}, nil)
	}
	var imp struct {
		ConversationID string `json:"conversationId"`
		Existing       bool   `json:"existing"`
	}
	if fail := s.moveCall(ctx, u, dst.m, "import", map[string]any{
		"opId": req.OpID, "bundleEnc": exp.BundleEnc, "provider": req.Provider, "profile": req.Profile,
		"model": map[string]string{"id": req.Model.ID, "effort": req.Model.Effort}, "withoutFiles": req.WithoutFiles, "key": key,
	}, &imp); fail != nil {
		if !fail.refused {
			discard() // the chat may be there although the answer is not
		}
		writeMoveFail(w, fail)
		return
	}
	// The last look at the source; a chat that moved on meanwhile stays where it is, and the target's copy goes. A copy
	// an earlier run left there stays: the person may have written in it since.
	undo := func() {
		bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), moveProbeTime)
		defer cancel()
		_ = s.moveCall(bg, u, src.m, "release", map[string]string{"opId": req.OpID, "conversationId": req.ConvID}, nil)
		if !imp.Existing {
			discard()
		}
	}
	if fail := s.moveCall(ctx, u, src.m, "hold", map[string]string{
		"opId": req.OpID, "conversationId": req.ConvID, "fence": exp.Fence,
	}, nil); fail != nil {
		undo()
		writeMoveFail(w, fail)
		return
	}
	if fail := s.moveSeal(ctx, u, src.m, map[string]any{
		"opId": req.OpID, "conversationId": req.ConvID,
		"to": map[string]string{"machineId": dst.m.ID, "name": dst.m.Name, "conversationId": imp.ConversationID},
	}); fail != nil {
		if fail.refused {
			undo()
			writeMoveFail(w, fail)
			return
		}
		// Nobody knows whether the source is sealed. If it is, the target's chat is the only one that goes on, so it
		// stays; if it is not, the source's hold runs out by itself and there are two.
		s.log.Warn("chat move: the source did not confirm the last step, the target's chat stays", "machine", src.m.ID, "code", fail.Code)
		writeMoveFail(w, &moveFail{Status: http.StatusBadGateway, Code: "seal_unknown",
			Text: "Чат уже есть на машине «" + dst.m.Name + "», но «" + src.m.Name + "» не подтвердила перенос. Продолжайте чат на новой машине"})
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{
		"targetMachineId": dst.m.ID, "targetName": dst.m.Name, "convId": imp.ConversationID,
	})
}

// moveSeal asks the source for the last step, whoever still waits for the move. The step is idempotent for its
// operation, so a lost answer is asked for again: only the runtime's own refusal says the source is not sealed.
func (s *Service) moveSeal(ctx context.Context, u store.User, src store.Machine, seal any) *moveFail {
	bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), moveStepTimeout)
	defer cancel()
	for try := 1; ; try++ {
		fail := s.moveCall(bg, u, src, "seal", seal, nil)
		if fail == nil || fail.refused || try == moveSealTries {
			return fail
		}
		select {
		case <-bg.Done():
			return fail
		case <-time.After(moveSealPause):
		}
	}
}

// resumeOn says whether a chat of a machine that is off may go on on another from its resume snapshot (flag
// chat.resume): only between two machines of the person themselves. A machine the person merely
// administers is never a side: its snapshots are another person's.
func (s *Service) resumeOn(ctx context.Context, u store.User, src, dst moveSide) bool {
	return s.resumeFrom(ctx, u, src) && dst.m.CreatedBy == u.ID && s.gate.On(ctx, store.OrgKey(dst.sp), features.ChatResume)
}

// resumeFrom says whether the person may continue chats of this machine from its snapshots at all: the machine is
// theirs and its organization has the flag.
func (s *Service) resumeFrom(ctx context.Context, u store.User, src moveSide) bool {
	return s.gate != nil && u.ID != "" && src.m.CreatedBy == u.ID && s.gate.On(ctx, store.OrgKey(src.sp), features.ChatResume)
}

// moveResume continues the chat on the target from the snapshot its machine left in the person's resume room. The
// target reads the room and the person's key itself; the hub passes neither. The source, off, is not sealed: when it
// is back, its copy of the chat is still there as it was.
func (s *Service) moveResume(w http.ResponseWriter, r *http.Request, u store.User, src, dst moveSide, req moveRequest) {
	var imp struct {
		ConversationID string `json:"conversationId"`
	}
	if fail := s.moveCall(r.Context(), u, dst.m, "resume", map[string]any{
		"sourceMachine": src.m.ID, "conversationId": req.ConvID, "provider": req.Provider, "profile": req.Profile,
		"model": map[string]string{"id": req.Model.ID, "effort": req.Model.Effort}, "withoutFiles": req.WithoutFiles,
	}, &imp); fail != nil {
		writeMoveFail(w, fail)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"targetMachineId": dst.m.ID, "targetName": dst.m.Name, "convId": imp.ConversationID, "fromSnapshot": true,
	})
}
