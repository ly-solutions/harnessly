package handoff

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/agents"
)

const MaxCodexMoveRollout = 4 << 20

// ReadCodexMoveRollout accepts only a native Codex session file in the user's
// session store. The authenticated move envelope carries the resulting bytes.
func ReadCodexMoveRollout(root, path, sessionID string) ([]byte, error) {
	if !agents.IsUUID(sessionID) || !strings.HasSuffix(path, "-"+sessionID+".jsonl") {
		return nil, errors.New("invalid Codex session")
	}
	store, err := filepath.EvalSymlinks(filepath.Join(root, "sessions"))
	if err != nil {
		return nil, err
	}
	transcript, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, err
	}
	relative, err := filepath.Rel(store, transcript)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return nil, errors.New("Codex session is outside the session store")
	}
	opened, err := os.OpenRoot(store)
	if err != nil {
		return nil, err
	}
	defer opened.Close()
	file, err := opened.Open(relative)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("not a regular Codex rollout")
	}
	data, err := io.ReadAll(io.LimitReader(file, MaxCodexMoveRollout+1))
	if err != nil || len(data) == 0 || len(data) > MaxCodexMoveRollout {
		return nil, errors.New("Codex rollout exceeds the move limit")
	}
	return data, nil
}

func InstallCodexMoveRollout(root, cwd, sessionID string, timestamp time.Time, input []byte) (string, error) {
	if !filepath.IsAbs(root) || !filepath.IsAbs(cwd) || !agents.IsUUID(sessionID) ||
		len(input) == 0 || len(input) > MaxCodexMoveRollout {
		return "", errors.New("invalid Codex startup data")
	}
	var out bytes.Buffer
	s := bufio.NewScanner(bytes.NewReader(input))
	s.Buffer(make([]byte, 4096), MaxCodexMoveRollout)
	seenMeta := false
	for s.Scan() {
		if len(bytes.TrimSpace(s.Bytes())) == 0 {
			continue
		}
		var line map[string]json.RawMessage
		if err := json.Unmarshal(s.Bytes(), &line); err != nil {
			return "", err
		}
		kind := string(line["type"])
		if !seenMeta && kind != `"session_meta"` {
			return "", errors.New("missing initial Codex session metadata")
		}
		switch kind {
		case `"session_meta"`:
			if seenMeta {
				return "", errors.New("duplicate session metadata")
			}
			seenMeta = true
			var payload, portable map[string]json.RawMessage
			if json.Unmarshal(line["payload"], &payload) != nil || payload == nil {
				return "", errors.New("invalid Codex session metadata")
			}
			portable = map[string]json.RawMessage{}
			// Only keep format/provider metadata. The target starts under its own
			// cwd, current permission settings, hooks and connected tool list.
			for _, name := range []string{"cli_version"} {
				if value := payload[name]; len(value) != 0 {
					portable[name] = value
				}
			}
			portable["id"], _ = json.Marshal(sessionID)
			portable["cwd"], _ = json.Marshal(cwd)
			portable["timestamp"], _ = json.Marshal(timestamp.UTC().Format(time.RFC3339Nano))
			portable["originator"] = json.RawMessage(`"codex_cli_rs"`)
			portable["source"] = json.RawMessage(`"cli"`)
			line["payload"], _ = json.Marshal(portable)
		case `"response_item"`:
		case `"compacted"`:
			var payload map[string]json.RawMessage
			if json.Unmarshal(line["payload"], &payload) != nil || payload == nil {
				return "", errors.New("invalid Codex compaction")
			}
			delete(payload, "resume_metadata")
			line["payload"], _ = json.Marshal(payload)
		case `"event_msg"`:
			var event struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(line["payload"], &event) != nil || !portableCodexEvent(event.Type) {
				continue
			}
		default:
			continue
		}
		// In particular we omit old turn_context, dynamic tools, world state
		// and reference checkpoints. Codex re-injects the target's context.
		delete(line, "ordinal")
		if err := json.NewEncoder(&out).Encode(line); err != nil {
			return "", err
		}
	}
	if err := s.Err(); err != nil {
		return "", err
	}
	if !seenMeta {
		return "", errors.New("missing Codex session metadata")
	}
	dir := filepath.Join(root, "sessions", timestamp.Format("2006"), timestamp.Format("01"), timestamp.Format("02"))
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "rollout-"+timestamp.Format("2006-01-02T15-04-05")+"-"+sessionID+".jsonl")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	_, err = f.Write(out.Bytes())
	if err := errors.Join(err, f.Close()); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}

func portableCodexEvent(kind string) bool {
	switch kind {
	case "user_message", "agent_message", "agent_reasoning", "turn_started", "turn_complete",
		"task_started", "task_complete", "turn_aborted", "thread_rolled_back", "token_count":
		return true
	}
	return false
}
