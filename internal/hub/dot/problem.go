package dot

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// One trouble is one message: an event of a connection that tells again what a message of the last day
// already told (the same failing backup, the same crash loop) does not make a new message. It updates that one with
// «ещё N раз, последний в 01:05 МСК», without a push or a started chat, so a problem is told at most once a day.
const problemWindow = 24 * time.Hour

const problemPrefix = "dm_pb_"

var (
	problemNumber = regexp.MustCompile(`[\p{L}\p{N}_-]*\p{N}[\p{L}\p{N}_-]*`)
	problemTail   = regexp.MustCompile(`\n\nЕщё (\d+) раза?, последний в \d\d:\d\d МСК\.$`)
)

// problemKey is the trouble an event of a hub connection tells: its source and its headline with the numbers, pod
// suffixes and dates taken out. "" — not one to fold: a person's message, an event with no headline.
func problemKey(run WorkerRun) string {
	if run.TriggerKind != TriggerDelta {
		return ""
	}
	var e BusDeltaContext
	if json.Unmarshal([]byte(run.PromptContext), &e) != nil || !strings.HasPrefix(e.Source, "mcp:") {
		return ""
	}
	summary := strings.TrimSpace(e.Summary)
	if summary == "" && len(e.Batch) > 0 {
		summary = strings.TrimSpace(e.Batch[0].Summary)
	}
	if summary == "" || summary == strings.TrimSpace(e.Facts["trigger"]) {
		return ""
	}
	norm := strings.Join(strings.Fields(problemNumber.ReplaceAllString(strings.ToLower(summary), "#")), " ")
	return strings.ToLower(e.Source) + "|" + norm
}

func problemHash(user, key string) string {
	sum := sha256.Sum256([]byte(user + "|" + key))
	return hex.EncodeToString(sum[:12])
}

// foldProblem updates the message of the last day that told the same trouble; it tells whether it did. When there is
// none, it gives the id the new message takes, so the next repeat finds it.
func (s *Service) foldProblem(ctx context.Context, user, key string) (folded *Message, newID string, err error) {
	prefix := problemPrefix + problemHash(user, key) + "_"
	now := s.d.Now()
	var id, body string
	var created int64
	err = s.d.DB.QueryRow(ctx, `SELECT id, body, created_at FROM dot_messages
		WHERE user_id = ? AND id LIKE ? AND thread_id IS NULL ORDER BY created_at DESC LIMIT 1`, user, prefix+"%").Scan(&id, &body, &created)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && now.Sub(time.UnixMilli(created)) >= problemWindow) {
		return nil, prefix + strconv.FormatInt(now.UnixMilli(), 36), nil
	}
	if err != nil {
		return nil, "", err
	}
	n := 1
	if m := problemTail.FindStringSubmatch(body); m != nil {
		n, _ = strconv.Atoi(m[1])
		n++
		body = strings.TrimSuffix(body, m[0])
	}
	body += fmt.Sprintf("\n\nЕщё %d %s, последний в %s МСК.", n, timesWord(n), now.In(msk).Format("15:04"))
	if _, err := s.d.DB.Exec(ctx, `UPDATE dot_messages SET body = ? WHERE id = ? AND user_id = ?`, body, id, user); err != nil {
		return nil, "", err
	}
	return &Message{ID: id, UserID: user, Role: RoleDot, Body: body, SourceKind: SourceExternal, CreatedAt: created}, "", nil
}

var msk = time.FixedZone("MSK", 3*3600)

func timesWord(n int) string {
	if n%100 >= 12 && n%100 <= 14 {
		return "раз"
	}
	switch n % 10 {
	case 2, 3, 4:
		return "раза"
	}
	return "раз"
}
