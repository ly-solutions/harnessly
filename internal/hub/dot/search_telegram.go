package dot

import (
	"context"
	"crypto/hmac"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/scriptbox"
)

// VerifySearchRun lets only a live worker on its assigned machine attribute a read to a run.
func (s *Service) VerifySearchRun(ctx context.Context, user, machine, run, proof string, req SearchRequest) bool {
	if machine == "" || run == "" || proof == "" {
		return false
	}
	var hash string
	err := s.d.DB.QueryRow(ctx, `SELECT result_token_hash FROM dot_worker_runs WHERE id=? AND user_id=? AND machine_id=? AND status=? AND timeout_at>?`, run, user, machine, RunRunning, s.d.Now().UnixMilli()).Scan(&hash)
	if err != nil || hash == "" {
		return false
	}
	want := hubproto.GraphSearchProof(hash, run, req.Query, req.About, req.Scope, req.Need)
	return hmac.Equal([]byte(want), []byte(proof))
}

func telegramSourceChat(src Source) string {
	if src.Sensitive || (src.Kind != "telegram" && src.Kind != "chat" && src.Kind != "channel") {
		return ""
	}
	chat, ok := strings.CutPrefix(src.Locator, "tg:")
	id, err := strconv.ParseInt(chat, 10, 64)
	if !ok || err != nil || id == 0 || strconv.FormatInt(id, 10) != chat {
		return ""
	}
	return chat
}

// Resolve once per search. A numeric source does not identify which of several accounts to use.
func (s *Service) telegramSearcher(ctx context.Context, user string) (SourceSearcher, string) {
	if s.d.Sources == nil {
		return nil, "Нет доступа к подключениям"
	}
	conns, err := s.d.Sources.OwnConnections(ctx, user)
	if err != nil {
		return nil, "Не удалось проверить подключения"
	}
	var conn string
	for _, c := range conns {
		if c.Kind != "connector" || c.Config["connector"] != "telegram-account" || c.Config[hubproto.ConfigOriginID] == "" || !c.Managed || c.Version <= 0 {
			continue
		}
		if conn != "" {
			return nil, "Несколько аккаунтов Telegram, уточни подключение по событию"
		}
		conn = c.ID
	}
	if conn == "" {
		return nil, "Нет управляемого подключения Telegram, проверь harnessly connectors"
	}
	broker := s.d.Sources.WatchBroker(user, "dot-case", []string{conn})
	return func(ctx context.Context, owner string, src Source, query string, since, until int64) ([]SearchHit, error) {
		chat := telegramSourceChat(src)
		if owner != user || chat == "" || strings.TrimSpace(query) == "" {
			return nil, errors.New("нет однозначного чата")
		}
		args, _ := json.Marshal(map[string]string{"chat": chat, "q": query, "limit": "5"})
		raw, err := broker(ctx, scriptbox.FilterRequest{Connection: conn, Operation: "call", Target: "search", Args: args})
		if err != nil {
			return nil, errors.New("поиск Telegram недоступен, проверь подключение")
		}
		return telegramSearchHits(raw, chat, since, until)
	}, ""
}

func telegramSearchHits(raw json.RawMessage, chat string, since, until int64) ([]SearchHit, error) {
	var res struct {
		StructuredContent struct {
			Messages []struct {
				Chat string
				ID   int
				At   int64
				Text string
				Out  bool
			}
		}
	}
	if json.Unmarshal(raw, &res) != nil || res.StructuredContent.Messages == nil {
		return nil, errors.New("нет структурированного ответа Telegram, проверь через connector read")
	}
	var hits []SearchHit
	for _, m := range res.StructuredContent.Messages {
		if m.Chat != chat || m.ID <= 0 || m.At <= 0 {
			return nil, errors.New("ответ не соответствует чату или сообщению")
		}
		if m.At < since || (until > 0 && m.At >= until) {
			continue
		}
		who := "входящее"
		if m.Out {
			who = "исходящее"
		}
		hits = append(hits, SearchHit{Ref: "tg:" + chat + "/" + strconv.Itoa(m.ID), Title: "Telegram · " + who, Snippet: clip(m.Text, 800), At: m.At, Candidate: true})
	}
	return hits, nil
}

const telegramSearchBudget = 12 * time.Second
