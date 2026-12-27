package connect

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base32"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/ly-solutions/harnessly/internal/connect/remote"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/privatefile"
)

// codeTTL is how long a pairing code stays good.
const codeTTL = 30 * time.Minute

// DeviceRec is a paired device as the runtime keeps it.
type DeviceRec struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	OS       string    `json:"os"`
	Arch     string    `json:"arch"`
	Pub      []byte    `json:"pub"`
	Created  time.Time `json:"created"`
	LastSeen time.Time `json:"lastSeen,omitempty"`
	Version  string    `json:"version,omitempty"`
	Online   bool      `json:"online"`
	Running  int       `json:"running"`
}

// Server is the runtime's side.
type Server struct {
	Dir  string // where devices.json lives
	Logf func(format string, a ...any)

	// URL is the runtime's address as devices reach it (RUNTIME_CONNECT_URL); "": the host the request came to.
	URL string
	// Releases is the GitHub repository of the connect-v* releases the install script downloads (DefaultReleases);
	// Download, when set, is a folder of release files to use instead (a mirror, a test).
	Releases, Download string
	relCache

	once     sync.Once
	mu       sync.Mutex
	devices  map[string]*DeviceRec
	codes    map[string]time.Time
	nonces   map[string]time.Time
	links    map[string]*srvLink
	sessions map[uint64]*session
	nextSID  atomic.Uint64
	fsWait   map[uint64]chan *FSResp
	folders  []remote.Folder
	chats    map[string]ChatRoute // by conversation: chats switched to a device (chats.json)

	// RunCLI runs the harnessly CLI for a chat (its Ctx): the shim on the device. Nil refuses.
	RunCLI func(ctx map[string]string, args []string, stdin []byte) (code int, stdout, stderr []byte)
	// Secrets gives the values of the safe's secrets for a chat's `secret run` on the device. Nil refuses.
	Secrets func(ctx map[string]string, names []string) (map[string]string, error)
}

// shim answers the device's harnessly shim, for a command of a chat that is running now and only for its device.
func (s *Server) shim(l *srvLink, m Msg) {
	id, _ := strconv.ParseUint(m.Exec, 10, 64)
	ss := s.session(id)
	reply := Msg{T: m.T + "r", SID: m.SID}
	switch {
	case ss == nil || ss.dev != l.dev:
		reply.Code, reply.Stderr = 1, []byte("harnessly: команда агента уже закончилась\n")
	case m.T == "cli" && s.RunCLI != nil:
		reply.Code, reply.Stdout, reply.Stderr = s.RunCLI(ss.ctx, m.Args, m.Data)
	case m.T == "secrets" && s.Secrets != nil:
		env, err := s.Secrets(ss.ctx, m.Args)
		if err != nil {
			reply.Code, reply.Error = 1, err.Error()
		}
		reply.Env = env
	default:
		reply.Code, reply.Stderr = 1, []byte("harnessly: этот runtime не принимает команды с устройства\n")
	}
	l.sendMsg(reply)
}

type srvLink struct {
	dev  string
	ws   *websocket.Conn
	out  chan outFrame
	done chan struct{}
	once sync.Once
}

func (l *srvLink) close() { l.once.Do(func() { close(l.done) }) }

func (l *srvLink) sendMsg(m Msg) bool {
	b, _ := json.Marshal(m)
	select {
	case l.out <- outFrame{b: b}:
		return true
	case <-l.done:
		return false
	}
}

// session is one command between its wrapper and its device; it outlives the device's link.
type session struct {
	id      uint64
	dev     string
	wrapper chan outFrame
	done    chan struct{}
	once    sync.Once
	mu      sync.Mutex
	got     [2]int64
	pending []Msg // signals and stdin that came while the device was away
	ctx     map[string]string
}

func (s *session) finish() { s.once.Do(func() { close(s.done) }) }

func (s *session) toWrapper(f outFrame) {
	select {
	case s.wrapper <- f:
	case <-s.done:
	}
}

func (s *session) toWrapperMsg(m Msg) {
	b, _ := json.Marshal(m)
	s.toWrapper(outFrame{b: b})
}

func (s *Server) logf(format string, a ...any) {
	if s.Logf != nil {
		s.Logf(format, a...)
	}
}

func (s *Server) init() {
	s.once.Do(func() {
		s.devices = map[string]*DeviceRec{}
		s.codes = map[string]time.Time{}
		s.nonces = map[string]time.Time{}
		s.links = map[string]*srvLink{}
		s.sessions = map[uint64]*session{}
		s.fsWait = map[uint64]chan *FSResp{}
		s.nextSID.Store(uint64(time.Now().UnixNano()))
		if raw, err := os.ReadFile(filepath.Join(s.Dir, "folders.json")); err == nil {
			_ = json.Unmarshal(raw, &s.folders)
		}
		remote.Set(s.folders)
		s.loadChats()
		raw, err := os.ReadFile(filepath.Join(s.Dir, "devices.json"))
		if err == nil {
			var list []*DeviceRec
			if json.Unmarshal(raw, &list) == nil {
				for _, d := range list {
					s.devices[d.ID] = d
				}
			}
		}
	})
}

// save writes the devices; s.mu is held.
func (s *Server) save() error {
	list := make([]*DeviceRec, 0, len(s.devices))
	for _, d := range s.devices {
		c := *d
		c.Online, c.Running = false, 0
		list = append(list, &c)
	}
	slices.SortFunc(list, func(a, b *DeviceRec) int { return a.Created.Compare(b.Created) })
	return s.keep("devices.json", list)
}

// keep writes one of the server's lists; a failure is also told in the journal.
func (s *Server) keep(name string, list any) error {
	raw, err := json.MarshalIndent(list, "", "  ")
	if err == nil {
		err = privatefile.Replace(filepath.Join(s.Dir, name), raw)
	}
	if err != nil {
		s.logf("connect: %s not written: %v", name, err)
	}
	return err
}

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

func randomID(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return strings.ToLower(b32.EncodeToString(b))
}

// Load reads the devices and folders now: the folders must be known before the first chat starts.
func (s *Server) Load() { s.init() }

// Folders are the device folders chats can start in.
func (s *Server) Folders() []remote.Folder {
	s.init()
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]remote.Folder(nil), s.folders...)
}

// AddFolder makes dir (the device's own form of the path) a folder chats can start in on that device.
func (s *Server) AddFolder(device, dir string) (remote.Folder, error) {
	s.init()
	dir = path.Clean(strings.TrimSpace(dir))
	if !strings.HasPrefix(dir, "/") {
		return remote.Folder{}, errors.New("нужен полный путь на устройстве (/Users/… или /c/Users/… для Windows)")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.find(device)
	if d == nil {
		return remote.Folder{}, errors.New("нет такого устройства")
	}
	f := remote.Folder{Device: d.ID, Dir: dir}
	s.folders = slices.DeleteFunc(s.folders, func(o remote.Folder) bool { return o.Dir == dir })
	s.folders = append(s.folders, f)
	return f, s.saveFolders()
}

// RemoveFolder forgets a device folder; false when there was none.
func (s *Server) RemoveFolder(dir string) (bool, error) {
	s.init()
	dir = path.Clean(strings.TrimSpace(dir))
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.folders)
	s.folders = slices.DeleteFunc(s.folders, func(o remote.Folder) bool { return o.Dir == dir })
	if len(s.folders) == n {
		return false, nil
	}
	return true, s.saveFolders()
}

// saveFolders writes the folders and tells the runtime's places that check folders; s.mu is held.
func (s *Server) saveFolders() error {
	remote.Set(s.folders)
	return s.keep("folders.json", s.folders)
}

// Route is where a chat in folder cwd runs: its device (id, name, OS) when cwd is a device folder.
func (s *Server) Route(cwd string) (DeviceRec, string, bool) {
	s.init()
	f, ok := remote.Of(cwd)
	if !ok {
		return DeviceRec{}, "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.devices[f.Device]
	if d == nil {
		return DeviceRec{}, "", false
	}
	c := *d
	c.Pub = nil
	_, c.Online = s.links[d.ID]
	return c, f.Dir, true
}

// IssueCode gives a one-time pairing code, good for 30 minutes.
func (s *Server) IssueCode() (string, time.Time) {
	s.init()
	code := "hx_" + randomID(15)[:24]
	exp := time.Now().Add(codeTTL)
	s.mu.Lock()
	for c, e := range s.codes {
		if time.Now().After(e) {
			delete(s.codes, c)
		}
	}
	s.codes[code] = exp
	s.mu.Unlock()
	return code, exp
}

// Devices lists the paired devices, online first.
func (s *Server) Devices() []DeviceRec {
	s.init()
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]DeviceRec, 0, len(s.devices))
	for _, d := range s.devices {
		c := *d
		_, c.Online = s.links[d.ID]
		for _, ss := range s.sessions {
			if ss.dev == d.ID {
				c.Running++
			}
		}
		c.Pub = nil
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b DeviceRec) int {
		if a.Online != b.Online {
			if a.Online {
				return -1
			}
			return 1
		}
		return a.Created.Compare(b.Created)
	})
	return out
}

// Revoke forgets a device: its link is closed and it cannot dial again. An error says the lists were not written: the
// device is cut off now, and would be known again after a restart.
func (s *Server) Revoke(idOrName string) (bool, error) {
	s.init()
	s.mu.Lock()
	d := s.find(idOrName)
	if d == nil {
		s.mu.Unlock()
		return false, nil
	}
	delete(s.devices, d.ID)
	s.folders = slices.DeleteFunc(s.folders, func(o remote.Folder) bool { return o.Device == d.ID })
	err := s.saveFolders()
	for conv, c := range s.chats {
		if c.Device == d.ID {
			delete(s.chats, conv)
		}
	}
	l := s.links[d.ID]
	delete(s.links, d.ID)
	err = errors.Join(err, s.saveChats(), s.save())
	s.mu.Unlock()
	if l != nil {
		l.ws.Close(statusRevoked, "revoked")
		l.close()
	}
	return true, err
}

// find is a device by id or by name (any case); s.mu is held.
func (s *Server) find(idOrName string) *DeviceRec {
	if d := s.devices[idOrName]; d != nil {
		return d
	}
	for _, d := range s.devices {
		if strings.EqualFold(d.Name, idOrName) {
			return d
		}
	}
	return nil
}

type registerReq struct {
	Code string `json:"code"`
	Name string `json:"name"`
	OS   string `json:"os"`
	Arch string `json:"arch"`
	Pub  []byte `json:"pub"`
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// ServeRegister is POST /connect/v1/register: a pairing code and the device's public key make a device.
func (s *Server) ServeRegister(w http.ResponseWriter, r *http.Request) {
	s.init()
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST only"})
		return
	}
	var req registerReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad request"})
		return
	}
	req.Code = strings.ToLower(strings.TrimSpace(req.Code))
	if len(req.Pub) != ed25519.PublicKeySize {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad public key"})
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 80 {
		name = "device"
	}
	s.mu.Lock()
	exp, ok := s.codes[req.Code]
	if !ok || time.Now().After(exp) {
		s.mu.Unlock()
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "код неверный или истёк: возьмите новый"})
		return
	}
	d := &DeviceRec{ID: "d-" + randomID(10), Name: name, OS: req.OS, Arch: req.Arch, Pub: req.Pub, Created: time.Now().UTC()}
	s.devices[d.ID] = d
	if err := s.save(); err != nil {
		// The code stays good: the pairing can be tried again.
		delete(s.devices, d.ID)
		s.mu.Unlock()
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "the device could not be saved"})
		return
	}
	delete(s.codes, req.Code)
	s.mu.Unlock()
	s.logf("connect: paired %s (%s, %s/%s)", d.ID, d.Name, d.OS, d.Arch)
	writeJSON(w, http.StatusOK, map[string]string{"id": d.ID, "name": d.Name})
}

// ServeDial is GET /connect/v1/dial: a device's link.
func (s *Server) ServeDial(w http.ResponseWriter, r *http.Request) {
	s.init()
	a, err := hubproto.ParseDialHeader(r.Header.Get("Authorization"))
	if err != nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if p := r.Header.Get("X-Connect-Proto"); p != strconv.Itoa(Protocol) {
		http.Error(w, "protocol "+strconv.Itoa(Protocol)+" required", http.StatusUpgradeRequired)
		return
	}
	s.mu.Lock()
	d := s.devices[a.MachineID]
	var pub ed25519.PublicKey
	if d != nil {
		pub = d.Pub
	}
	s.mu.Unlock()
	if d == nil {
		http.Error(w, "unknown or revoked device", http.StatusForbidden)
		return
	}
	if hubproto.VerifyDial(pub, a, strings.ToLower(r.Host), time.Now()) != nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	s.mu.Lock()
	now := time.Now()
	for n, t := range s.nonces {
		if now.Sub(t) > hubproto.NonceMemory {
			delete(s.nonces, n)
		}
	}
	// Looked up and kept under one lock: of two copies of a dial only one passes.
	_, replay := s.nonces[a.Nonce]
	s.nonces[a.Nonce] = now
	s.mu.Unlock()
	if replay {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return
	}
	ws.SetReadLimit(64 << 20)
	l := &srvLink{dev: d.ID, ws: ws, out: make(chan outFrame, 256), done: make(chan struct{})}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go linkWriter(ctx, ws, l.out, l.done)
	go linkPinger(ctx, ws, l.done)
	err = s.serveLink(ctx, l)
	l.close()
	ws.CloseNow()
	s.mu.Lock()
	if s.links[d.ID] == l {
		delete(s.links, d.ID)
		if rec := s.devices[d.ID]; rec != nil {
			rec.LastSeen = time.Now().UTC()
		}
	}
	s.mu.Unlock()
	s.logf("connect: %s offline (%v)", d.ID, err)
}

func linkWriter(ctx context.Context, ws *websocket.Conn, out chan outFrame, done chan struct{}) {
	for {
		select {
		case <-done:
			return
		case f := <-out:
			wctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			typ := websocket.MessageText
			if f.binary {
				typ = websocket.MessageBinary
			}
			err := ws.Write(wctx, typ, f.b)
			cancel()
			if err != nil {
				ws.CloseNow()
				return
			}
		}
	}
}

func linkPinger(ctx context.Context, ws *websocket.Conn, done chan struct{}) {
	t := time.NewTicker(pingEvery)
	defer t.Stop()
	for {
		select {
		case <-done:
			return
		case <-ctx.Done():
			return
		case <-t.C:
			pctx, cancel := context.WithTimeout(ctx, pingTimeout)
			err := ws.Ping(pctx)
			cancel()
			if err != nil {
				ws.CloseNow()
				return
			}
		}
	}
}

func (s *Server) serveLink(ctx context.Context, l *srvLink) error {
	// The first frame is the device's hello.
	typ, b, err := l.ws.Read(ctx)
	if err != nil {
		return err
	}
	var hello Msg
	if typ != websocket.MessageText || json.Unmarshal(b, &hello) != nil || hello.T != "hello" {
		return errors.New("no hello")
	}
	s.mu.Lock()
	old := s.links[l.dev]
	s.links[l.dev] = l
	if rec := s.devices[l.dev]; rec != nil {
		rec.OS, rec.Arch, rec.Version, rec.LastSeen = hello.OS, hello.Arch, hello.Version, time.Now().UTC()
		_ = s.save() // told in the journal by keep
	}
	var resume, lost []*session
	for _, ss := range s.sessions {
		if ss.dev != l.dev {
			continue
		}
		if slices.Contains(hello.SIDs, strconv.FormatUint(ss.id, 10)) {
			resume = append(resume, ss)
		} else {
			lost = append(lost, ss)
		}
	}
	s.mu.Unlock()
	if old != nil {
		old.close()
		old.ws.CloseNow()
	}
	s.logf("connect: %s online (%s/%s %s), %d to resume", l.dev, hello.OS, hello.Arch, hello.Version, len(resume))
	for _, ss := range lost {
		s.fail(ss, "команда потеряна: Connect на устройстве перезапускался")
	}
	for _, ss := range resume {
		ss.mu.Lock()
		got, pending := ss.got, ss.pending
		ss.pending = nil
		ss.mu.Unlock()
		l.sendMsg(Msg{T: "attach", SID: strconv.FormatUint(ss.id, 10), Out: got[0], Err: got[1]})
		for _, m := range pending {
			l.sendMsg(m)
		}
	}
	for {
		typ, b, err := l.ws.Read(ctx)
		if err != nil {
			return err
		}
		if typ == websocket.MessageBinary {
			kind, sid, off, payload, err := DecodeData(b)
			if err != nil || (kind != KindStdout && kind != KindStderr) {
				continue
			}
			if ss := s.session(sid); ss != nil && ss.dev == l.dev {
				ss.data(kind, off, payload)
			}
			continue
		}
		var m Msg
		if json.Unmarshal(b, &m) != nil {
			continue
		}
		id, _ := strconv.ParseUint(m.SID, 10, 64)
		if m.T == "cli" || m.T == "secrets" {
			go s.shim(l, m)
			continue
		}
		if m.T == "fsr" {
			s.mu.Lock()
			ch := s.fsWait[id]
			delete(s.fsWait, id)
			s.mu.Unlock()
			if ch != nil && m.FSR != nil {
				ch <- m.FSR
			}
			continue
		}
		ss := s.session(id)
		if ss == nil || ss.dev != l.dev {
			if m.T == "exit" {
				l.sendMsg(Msg{T: "release", SID: m.SID})
			}
			continue
		}
		switch m.T {
		case "exit":
			ss.toWrapperMsg(Msg{T: "exit", Code: m.Code, Files: m.Files})
			s.drop(ss)
			l.sendMsg(Msg{T: "release", SID: m.SID})
		case "gone":
			s.fail(ss, "команда потеряна на устройстве")
		}
	}
}

// data passes on the part of a chunk the wrapper has not had yet.
func (ss *session) data(kind byte, off int64, payload []byte) {
	i := int(kind - 1)
	ss.mu.Lock()
	got := ss.got[i]
	var gap int64
	switch {
	case off > got:
		gap = off - got
	case off+int64(len(payload)) <= got:
		ss.mu.Unlock()
		return
	default:
		payload = payload[got-off:]
		off = got
	}
	ss.got[i] = off + int64(len(payload))
	ss.mu.Unlock()
	if gap > 0 {
		note := "\n[harnessly connect: пропущено " + strconv.FormatInt(gap, 10) + " байт вывода]\n"
		ss.toWrapper(outFrame{binary: true, b: append([]byte{KindStderr}, note...)})
	}
	ss.toWrapper(outFrame{binary: true, b: append([]byte{kind}, payload...)})
}

func (s *Server) session(id uint64) *session {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessions[id]
}

func (s *Server) drop(ss *session) {
	s.mu.Lock()
	delete(s.sessions, ss.id)
	s.mu.Unlock()
}

// fail ends a session with a message for the wrapper.
func (s *Server) fail(ss *session, msg string) {
	ss.toWrapperMsg(Msg{T: "error", Error: msg})
	s.drop(ss)
}

func (s *Server) link(dev string) *srvLink {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.links[dev]
}

// toDevice sends a message for a session, or keeps it for the device's return.
func (s *Server) toDevice(ss *session, m Msg) {
	if l := s.link(ss.dev); l != nil && l.sendMsg(m) {
		return
	}
	ss.mu.Lock()
	ss.pending = append(ss.pending, m)
	ss.mu.Unlock()
}

// ServeExec is the wrapper's socket (the caller checks the cli-token): one command, start to exit.
func (s *Server) ServeExec(w http.ResponseWriter, r *http.Request) {
	s.init()
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true, CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(64 << 20)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	refuse := func(msg string) {
		b, _ := json.Marshal(Msg{T: "error", Error: msg})
		_ = ws.Write(ctx, websocket.MessageText, b)
		ws.Close(websocket.StatusNormalClosure, "")
	}
	typ, b, err := ws.Read(ctx)
	var m Msg
	if err != nil || typ != websocket.MessageText || json.Unmarshal(b, &m) != nil || m.T != "exec" {
		refuse("ожидался exec")
		return
	}
	s.mu.Lock()
	d := s.find(m.Device)
	var l *srvLink
	if d != nil {
		l = s.links[d.ID]
	}
	s.mu.Unlock()
	switch {
	case d == nil:
		refuse("устройство " + strconv.Quote(m.Device) + " не подключено к harnessly")
		return
	case l == nil:
		refuse("устройство «" + d.Name + "» офлайн: откройте Harnessly Connect на нём")
		return
	}
	ss := &session{id: s.nextSID.Add(1), dev: d.ID, wrapper: make(chan outFrame, 256), done: make(chan struct{}), ctx: m.Ctx}
	m.Ctx = nil
	s.mu.Lock()
	s.sessions[ss.id] = ss
	s.mu.Unlock()
	sid := strconv.FormatUint(ss.id, 10)
	m.SID, m.Device = sid, ""
	if !l.sendMsg(m) {
		s.drop(ss)
		refuse("устройство «" + d.Name + "» отключилось")
		return
	}
	// The wrapper's own frames: stdin and signals. Its socket closing first kills the command.
	go func() {
		defer cancel()
		for {
			typ, b, err := ws.Read(ctx)
			if err != nil {
				return
			}
			var in Msg
			if typ != websocket.MessageText || json.Unmarshal(b, &in) != nil {
				continue
			}
			switch in.T {
			case "stdin", "signal":
				in.SID = sid
				s.toDevice(ss, in)
			}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			if s.session(ss.id) != nil {
				s.drop(ss)
				s.toDevice(ss, Msg{T: "signal", SID: sid, Sig: "KILL"})
				if l := s.link(ss.dev); l != nil {
					l.sendMsg(Msg{T: "release", SID: sid})
				}
			}
			ss.finish()
			return
		case f := <-ss.wrapper:
			typ := websocket.MessageText
			if f.binary {
				typ = websocket.MessageBinary
			}
			if ws.Write(ctx, typ, f.b) != nil {
				cancel()
				continue
			}
			if !f.binary {
				var out Msg
				if json.Unmarshal(f.b, &out) == nil && (out.T == "exit" || out.T == "error") {
					ss.finish()
					ws.Close(websocket.StatusNormalClosure, "")
					return
				}
			}
		}
	}
}
