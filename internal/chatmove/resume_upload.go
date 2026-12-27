package chatmove

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/ly-solutions/harnessly/internal/filestore"
)

// ResumeUploader keeps the resume snapshots of a machine's chats in the hub's store, in the background: a chat whose
// history grew and that has been at rest for a whole tick (the turn is over, nothing more is coming) is sealed and put
// once; a chat that did not change since is not sent again. A turn never waits on it.
type ResumeUploader struct {
	Service *Service
	// Machine is this machine's id in the hub: the folder of the room it writes in.
	Machine string
	// List is every conversation of the machine, without waking any.
	List func() []string
	// State is the file that remembers which fence of each chat the store has, so a restart sends only what changed.
	State string
	// Every is the tick (DefaultResumeEvery when 0).
	Every time.Duration
	Log   *slog.Logger
	Now   func() time.Time

	sent   map[string]string // only a snapshot read back and opened successfully
	checks map[string]resumeCheck
	loaded bool
}

// DefaultResumeEvery is how often the uploader looks at the chats.
const DefaultResumeEvery = 15 * time.Second

type resumeCheck struct {
	Fence     string `json:"fence"`
	TitleHash string `json:"titleHash,omitempty"`
	Status    string `json:"status"`
	Next      int64  `json:"next,omitempty"`
	Verified  int64  `json:"verified,omitempty"`
}

type resumeState struct {
	Machine string                 `json:"machine"`
	Checks  map[string]resumeCheck `json:"checks"`
	Sent    map[string]string      `json:"sent"`
}

// Run ticks until ctx ends.
func (u *ResumeUploader) Run(ctx context.Context) {
	every := u.Every
	if every <= 0 {
		every = DefaultResumeEvery
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		u.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Tick waits for a stable transcript, including on first use. Never trust the
// legacy sent map: it also contained baselines and rejected uploads.
func (u *ResumeUploader) Tick(ctx context.Context) {
	if !u.loaded {
		u.load()
	}
	live := map[string]bool{}
	now := u.now().Unix()
	changed := false
	budget := 4
	for _, conv := range u.List() {
		if ctx.Err() != nil {
			return
		}
		live[conv] = true
		fence, ok := u.Service.Conv.Fence(conv)
		old := u.checks[conv]
		if !ok || fence == "" {
			if old.Status != "" {
				delete(u.checks, conv)
				delete(u.sent, conv)
				changed = true
			}
			continue
		}
		info, ok := u.Service.Conv.Info(conv)
		if !ok {
			continue
		}
		// A rename changes the bundle without writing to the transcript. Track it
		// locally, keeping the transcript's operation ID for idempotent imports.
		sum := sha256.Sum256([]byte(info.Title))
		titleHash := hex.EncodeToString(sum[:])
		if old.Fence != fence || old.TitleHash != "" && old.TitleHash != titleHash {
			delete(u.sent, conv)
			u.checks[conv] = resumeCheck{Fence: fence, TitleHash: titleHash, Status: "pending"}
			changed = true
			continue
		}
		if old.TitleHash == "" {
			// Pre-upgrade checks keep their staggered deadlines. The next verification
			// compares the actual stored title, even if it changed before the upgrade.
			old.TitleHash = titleHash
			u.checks[conv] = old
			changed = true
		}
		if old.Next > now || budget == 0 {
			continue
		}
		if info.Busy {
			continue
		}
		budget--
		op, cancel := context.WithTimeout(ctx, 60*time.Second)
		result := u.reconcile(op, conv, fence, info.Title)
		cancel()
		if ctx.Err() != nil {
			return
		}
		next := resumeCheck{Fence: fence, TitleHash: titleHash, Status: result, Next: now + 60}
		delete(u.sent, conv)
		switch result {
		case "verified":
			next.Verified = now
			next.Next = now + 86400
			u.sent[conv] = fence
		case CodeTooBig, CodeAlreadyMoved, CodeNoHistory:
			next.Next = now + 86400
		case CodeBusy:
			next.Next = 0
		}
		if result != "verified" && old.Status != result {
			u.log().Info("chat resume: snapshot pending", "conversation", conv, "reason", result)
		}
		u.checks[conv] = next
		changed = true
	}
	for conv := range u.checks {
		if !live[conv] {
			delete(u.checks, conv)
			delete(u.sent, conv)
			changed = true
		}
	}
	if changed {
		u.save()
	}
}

// Reopen the current revision with the same checks as a destination machine.
// A matching size on disk or even a successful PUT alone cannot prove recovery.
func (u *ResumeUploader) reconcile(ctx context.Context, conv, fence, title string) string {
	r := u.Service.Resume
	key, err := r.Key(ctx)
	if err != nil {
		return "key_unavailable"
	}
	path := ResumePath(u.Machine, conv)
	op := resumeOp(u.Machine, conv, fence)
	unchanged := func() bool {
		current, found := u.Service.Conv.Fence(conv)
		info, ok := u.Service.Conv.Info(conv)
		return found && current == fence && ok && !info.Busy && info.Title == title
	}
	valid := func() (bool, error) {
		e, err := r.Store.Current(ctx, path)
		if err != nil || e == nil || e.Deleted || e.Sha == "" {
			return false, err
		}
		var buf bytes.Buffer
		if err := r.Store.GetBlob(ctx, e.Sha, &limitWriter{w: &buf, left: maxSnapshot}); err != nil {
			return false, err
		}
		sum := sha256.Sum256(buf.Bytes())
		snap, err := readSnapshot(buf.Bytes())
		if hex.EncodeToString(sum[:]) != e.Sha || err != nil || snap.OpID != op {
			return false, nil
		}
		raw, err := Decrypt(key, op, Import, snap.BundleEnc)
		if err != nil {
			return false, err
		}
		plain, err := gunzipBundle(raw, maxResumeHistory)
		if err != nil {
			return false, err
		}
		bundle, err := decodeBundle(plain, maxResumeHistory)
		return err == nil && bundle.Title == title, err
	}
	if ok, err := valid(); err != nil {
		return "read_failed"
	} else if !ok {
		snap, got, ref := u.Service.SealResume(ctx, u.Machine, conv, key, u.now().UnixMilli())
		if ref != nil {
			return ref.Code
		}
		if got != fence {
			return CodeBusy
		}
		data, err := snapshotBytes(snap, maxSnapshot)
		if err == errSnapshotTooLarge {
			return CodeTooBig
		}
		if err != nil {
			return CodeInternal
		}
		if len(data) > filestore.MaxFileSize {
			return CodeTooBig
		}
		if !unchanged() {
			return CodeBusy
		}
		if _, err := r.Store.Put(ctx, path, data, u.Machine); err != nil {
			return "write_failed"
		}
		if ok, err := valid(); err != nil || !ok {
			return "verify_failed"
		}
	}
	if !unchanged() {
		return CodeBusy
	}
	return "verified"
}

func (u *ResumeUploader) load() {
	u.loaded = true
	u.sent = map[string]string{}
	u.checks = map[string]resumeCheck{}
	if u.State == "" {
		return
	}
	b, err := os.ReadFile(u.State)
	if err != nil {
		return
	}
	var st resumeState
	if json.Unmarshal(b, &st) == nil && st.Machine == u.Machine && st.Checks != nil {
		u.checks = st.Checks
		for id, v := range u.checks {
			if v.Status == "verified" && v.Verified > 0 {
				u.sent[id] = v.Fence
			}
		}
	}
}

func (u *ResumeUploader) save() {
	if u.State == "" {
		return
	}
	b, err := json.Marshal(resumeState{Machine: u.Machine, Sent: u.sent, Checks: u.checks})
	if err != nil {
		return
	}
	tmp := u.State + ".tmp"
	err = os.MkdirAll(filepath.Dir(u.State), 0o700)
	if err == nil {
		err = os.WriteFile(tmp, b, 0o600)
	}
	if err == nil {
		err = os.Rename(tmp, u.State)
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		u.log().Warn("chat resume: cannot keep the state", "err", err)
	}
}

func (u *ResumeUploader) log() *slog.Logger {
	if u.Log != nil {
		return u.Log
	}
	return slog.Default()
}

func (u *ResumeUploader) now() time.Time {
	if u.Now != nil {
		return u.Now()
	}
	return time.Now()
}
