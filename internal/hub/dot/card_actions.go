package dot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotreport"
	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
)

// Card lifecycle actions for the self-cleaning feed.
const (
	CardActionKeep               = "keep"
	CardActionHide               = "hide"
	CardActionClosed             = "closed"
	CardActionReplaceWithOutcome = "replace_with_outcome"
	CardActionUpdateCTA          = "update_cta"
	CardActionPreparedExecuting  = "prepared_executing"
	CardActionPreparedConfirmed  = "prepared_confirmed"
	CardActionPreparedApproved   = "prepared_approved"
	CardActionPreparedFailed     = "prepared_failed"
)

func isCardActionFinalized(action string) bool {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case CardActionPreparedConfirmed, CardActionPreparedExecuting, CardActionPreparedApproved:
		return true
	default:
		return false
	}
}

// PreparedActionHash computes a deterministic server-side content hash binding kind, channel, recipient,
// payload (including chatId), subject, and draftBody so confirmation can never apply to a mutated draft or spoofed chatId.
func PreparedActionHash(pa *dotreport.PreparedAction) string {
	if pa == nil {
		return ""
	}
	payloadRaw, _ := json.Marshal(pa.Payload)
	h := sha256.New()
	for _, part := range []string{
		strings.ToLower(strings.TrimSpace(pa.Kind)),
		strings.ToLower(strings.TrimSpace(pa.Channel)),
		strings.TrimSpace(pa.Recipient),
		strings.TrimSpace(pa.Subject),
		strings.TrimSpace(pa.DraftBody),
		string(payloadRaw),
	} {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	return "pah:" + hex.EncodeToString(h.Sum(nil))[:24]
}

// NormalizePreparedAction enforces hub-side security invariants on every agent-supplied PreparedAction before storage:
// - RecipientVerified is ALWAYS reset to false (only an interactive human session may verify a recipient on confirm).
// - RiskLevel is floored to at least "medium" for non-message actions, and "money_or_access" if money/access/transfer cues appear.
// - IdempotencyKey is always overwritten with the deterministic server-side PreparedActionHash.
func NormalizePreparedAction(pa *dotreport.PreparedAction) *dotreport.PreparedAction {
	if pa == nil || strings.TrimSpace(pa.Kind) == "" {
		return nil
	}
	cp := *pa
	cp.Kind = strings.ToLower(strings.TrimSpace(cp.Kind))
	cp.Channel = strings.ToLower(strings.TrimSpace(cp.Channel))
	cp.Recipient = strings.TrimSpace(cp.Recipient)
	cp.Subject = strings.TrimSpace(cp.Subject)
	cp.Summary = strings.TrimSpace(cp.Summary)
	// Never trust agent-supplied recipient verification (prevents prompt-injection BEC bypass).
	cp.RecipientVerified = false
	risk := strings.ToLower(strings.TrimSpace(cp.RiskLevel))
	if risk != "low" && risk != "medium" && risk != "high" && risk != "money_or_access" {
		risk = "medium"
	}
	if cp.Kind != "message" && risk == "low" {
		risk = "medium"
	}
	combined := strings.ToLower(cp.Kind + " " + cp.Summary + " " + cp.Subject + " " + cp.DraftBody)
	for _, kw := range []string{
		"оплат", "перевод", "перевож", "перевест", "реквизит", "счет", "счёт", "карт", "деньг", "доступ", "токен", "парол", "ключ",
		"₽", "руб", "usdt", "payment", "invoice", "wire", "transfer", "token", "password", "secret", "credential", "api key",
	} {
		if strings.Contains(combined, kw) {
			risk = "money_or_access"
			break
		}
	}
	cp.RiskLevel = risk
	cp.IdempotencyKey = PreparedActionHash(&cp)
	return &cp
}

// normalizePreparedActionForUser runs NormalizePreparedAction and then performs server-side known-contact
// verification ONLY for low-risk messages (never for money_or_access, high/medium risk, or non-message actions).
// Agent-supplied RecipientVerified is always ignored; only trusted hub state (user profile stakeholders,
// dot_sources, or prior mine=1 bus_events in the same Telegram chat) can mark a low-risk recipient verified.
func (s *Service) normalizePreparedActionForUser(ctx context.Context, userID string, pa *dotreport.PreparedAction) *dotreport.PreparedAction {
	norm := NormalizePreparedAction(pa)
	if norm == nil || s == nil || s.d.DB == nil || userID == "" {
		return norm
	}
	if norm.Kind == "message" && norm.RiskLevel == "low" && s.isKnownMessageRecipient(ctx, userID, norm) {
		norm.RecipientVerified = true
	}
	return norm
}

func (s *Service) isKnownMessageRecipient(ctx context.Context, userID string, pa *dotreport.PreparedAction) bool {
	if s == nil || s.d.DB == nil || userID == "" || pa == nil {
		return false
	}
	chatID, _ := pa.Payload["chatId"].(string)
	chatID = strings.TrimSpace(chatID)
	recip := strings.TrimSpace(pa.Recipient)
	if chatID == "" && recip == "" {
		return false
	}
	// 1. User's canonical profile stakeholders (only the user can curate VIPs, and known contacts are explicit).
	if prof, err := s.GetUserProfile(ctx, userID); err == nil {
		for _, st := range prof.Stakeholders {
			ref := strings.TrimSpace(st.Ref)
			name := strings.TrimSpace(st.Name)
			if chatID != "" && (strings.EqualFold(ref, chatID) || strings.EqualFold(ref, "tg:"+chatID)) {
				return true
			}
			if recip != "" && (strings.EqualFold(ref, recip) || strings.EqualFold(name, recip)) {
				return true
			}
		}
	}
	// 2. Registered source in dot_sources (by exact chatId or tg:<chatId>).
	if chatID != "" {
		var one int
		if err := s.d.DB.QueryRow(ctx, `SELECT 1 FROM dot_sources WHERE user_id = ? AND locator IN (?, ?) LIMIT 1`,
			userID, chatID, "tg:"+chatID).Scan(&one); err == nil && one == 1 {
			return true
		}
	}
	// 3. Prior outgoing message by the user themselves (mine = 1) in this exact Telegram chat on the event bus.
	if chatID != "" && strings.EqualFold(pa.Channel, "telegram") {
		var one int
		if err := s.d.DB.QueryRow(ctx, `SELECT 1 FROM bus_events
			WHERE owner_id = ? AND mine = 1 AND (thread = ? OR ext LIKE ? OR ext LIKE ?) LIMIT 1`,
			userID, chatID, chatID+":%", "tg:"+chatID+":%").Scan(&one); err == nil && one == 1 {
			return true
		}
	}
	return false
}

func preparedActionExecutable(pa dotreport.PreparedAction, hasTG bool) bool {
	if !strings.EqualFold(pa.Kind, "message") || !strings.EqualFold(pa.Channel, "telegram") || !hasTG {
		return false
	}
	chatID, _ := pa.Payload["chatId"].(string)
	return strings.TrimSpace(chatID) != "" && strings.TrimSpace(pa.DraftBody) != ""
}

// ApplyCardAction updates an existing feed card when a newer event makes an old CTA obsolete (hide),
// concludes a case with a concise outcome (replace_with_outcome), or refreshes its CTA / Last-Mile prepared_action (update_cta).
// hide and replace_with_outcome clear prepared_action_json so stale drafts can never be confirmed later.
// Finalized cards (prepared_confirmed / prepared_executing / prepared_approved) can never be reset by update_cta.
func (s *Service) ApplyCardAction(ctx context.Context, userID, msgID, action, outcomeText string, prepared *dotreport.PreparedAction) error {
	if s.d.DB == nil || userID == "" || msgID == "" {
		return nil
	}
	action = strings.ToLower(strings.TrimSpace(action))
	if action == "" && prepared != nil {
		action = CardActionUpdateCTA
	}
	switch action {
	case "", CardActionKeep:
		return nil
	case CardActionHide:
		_, err := s.d.DB.Exec(ctx, `UPDATE dot_messages SET card_hidden = 1, card_action = ?, prepared_action_json = ''
			WHERE id = ? AND user_id = ? AND COALESCE(card_action, '') <> ?`,
			CardActionHide, msgID, userID, CardActionPreparedExecuting)
		return err
	case CardActionReplaceWithOutcome:
		text := strings.TrimSpace(outcomeText)
		if text != "" {
			_, err := s.d.DB.Exec(ctx, `UPDATE dot_messages SET body = ?, actions_json = '[]', card_action = ?, prepared_action_json = ''
				WHERE id = ? AND user_id = ? AND COALESCE(card_action, '') <> ?`,
				text, CardActionReplaceWithOutcome, msgID, userID, CardActionPreparedExecuting)
			return err
		}
		_, err := s.d.DB.Exec(ctx, `UPDATE dot_messages SET actions_json = '[]', card_action = ?, prepared_action_json = ''
			WHERE id = ? AND user_id = ? AND COALESCE(card_action, '') <> ?`,
			CardActionReplaceWithOutcome, msgID, userID, CardActionPreparedExecuting)
		return err
	case CardActionUpdateCTA:
		prepJSON := ""
		if norm := s.normalizePreparedActionForUser(ctx, userID, prepared); norm != nil {
			if b, err := json.Marshal(norm); err == nil {
				prepJSON = string(b)
			}
		}
		_, err := s.d.DB.Exec(ctx, `UPDATE dot_messages
			SET card_action = ?, prepared_action_json = CASE WHEN ? <> '' THEN ? ELSE prepared_action_json END
			WHERE id = ? AND user_id = ?
			  AND COALESCE(card_action, '') NOT IN (?, ?, ?)`,
			CardActionUpdateCTA, prepJSON, prepJSON, msgID, userID,
			CardActionPreparedConfirmed, CardActionPreparedExecuting, CardActionPreparedApproved)
		return err
	default:
		return httpx.Invalid("cardAction", "Неизвестное действие карточки: "+action)
	}
}

// CloseCaseCard marks a case's active feed card as closed (visible with tag "closed" and reason in step_note,
// actions & draft cleared) instead of silently hiding it, so the user can audit which cards closed and why.
func (s *Service) CloseCaseCard(ctx context.Context, userID, caseID, reason string) error {
	if s == nil || s.d.DB == nil || userID == "" || caseID == "" {
		return nil
	}
	var msgID string
	if err := s.d.DB.QueryRow(ctx, `SELECT COALESCE(card_message_id, '') FROM dot_case_state WHERE case_id = ? AND user_id = ?`,
		caseID, userID).Scan(&msgID); err != nil || msgID == "" {
		return nil
	}
	note := "Закрыто"
	if r := strings.TrimSpace(reason); r != "" {
		note = "Закрыто · " + r
	}
	res, err := s.d.DB.Exec(ctx, `UPDATE dot_messages
		SET card_action = ?, actions_json = '[]', prepared_action_json = '', step_note = ?
		WHERE id = ? AND user_id = ? AND COALESCE(card_action, '') NOT IN (?, ?)`,
		CardActionClosed, note, msgID, userID, CardActionPreparedExecuting, CardActionClosed)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		s.noted(s.AddCardTag(ctx, userID, msgID, "closed", strings.TrimSpace(reason), "close:"+msgID))
	}
	s.noted(s.d.DB.Exec(ctx, `UPDATE dot_case_state SET card_message_id = '', version = version + 1, updated_at = ? WHERE case_id = ? AND user_id = ?`,
		s.d.Now().UnixMilli(), caseID, userID))
	s.noted(s.appendCaseLog(ctx, s.d.DB, userID, caseID, CaseLogEntry{
		Actor:   "hub",
		Kind:    "card_closed",
		Ref:     msgID,
		Summary: note,
	}, nil))
	return nil
}

// PreparedActionConfirmResult reports the outcome of explicit user confirmation on a Last-Mile prepared_action.
type PreparedActionConfirmResult struct {
	MessageID        string                    `json:"messageId"`
	IdempotencyKey   string                    `json:"idempotencyKey"`
	AlreadyConfirmed bool                      `json:"alreadyConfirmed,omitempty"`
	Confirmed        bool                      `json:"confirmed"`
	Executed         bool                      `json:"executed,omitempty"`
	Status           string                    `json:"status,omitempty"` // prepared_confirmed | prepared_approved | prepared_failed
	PreparedAction   *dotreport.PreparedAction `json:"preparedAction,omitempty"`
}

// ConfirmPreparedAction validates mandatory draft-hash match, idempotency, and BEC/recipient verification before atomically
// transitioning a Last-Mile prepared_action (executing supported connectors via prepared_executing -> prepared_confirmed,
// or marking non-executable drafts honestly as prepared_approved).
func (s *Service) ConfirmPreparedAction(ctx context.Context, userID, msgID, idempotencyKey string, verifiedOverride bool) (PreparedActionConfirmResult, error) {
	m, err := s.getMessage(ctx, userID, msgID)
	if err != nil {
		return PreparedActionConfirmResult{}, err
	}
	if m.CardHidden || m.caseRetired {
		return PreparedActionConfirmResult{}, httpx.New(http.StatusConflict, "card_obsolete", "Карточка устарела или скрыта")
	}
	if m.PreparedAction == nil || m.PreparedAction.Kind == "" {
		return PreparedActionConfirmResult{}, httpx.New(http.StatusBadRequest, "no_prepared_action", "У карточки нет подготовленного действия")
	}
	pa := *m.PreparedAction
	expectedHash := PreparedActionHash(&pa)
	reqKey := strings.TrimSpace(idempotencyKey)
	// Draft binding is mandatory: caller MUST prove it confirmed the exact current draft content & target chatId.
	if reqKey == "" || (reqKey != expectedHash && (strings.TrimSpace(pa.IdempotencyKey) == "" || reqKey != strings.TrimSpace(pa.IdempotencyKey))) {
		return PreparedActionConfirmResult{}, httpx.New(http.StatusConflict, "prepared_action_changed",
			"Черновик действия обновился или ключ не совпадает — обновите карточку и проверьте получателя заново")
	}
	key := expectedHash
	// Idempotency: if already confirmed/approved, never double-execute.
	if m.CardAction == CardActionPreparedConfirmed || m.CardAction == CardActionPreparedApproved {
		return PreparedActionConfirmResult{
			MessageID:        m.ID,
			IdempotencyKey:   key,
			AlreadyConfirmed: true,
			Confirmed:        true,
			Executed:         m.CardAction == CardActionPreparedConfirmed,
			Status:           m.CardAction,
			PreparedAction:   &pa,
		}, nil
	}
	if m.CardAction == CardActionPreparedExecuting {
		return PreparedActionConfirmResult{}, httpx.New(http.StatusConflict, "prepared_action_in_progress",
			"Действие уже выполняется — дождитесь завершения")
	}
	// BEC & Security Guard (Red-Team R02/L05): money/access requests or unverified recipients require explicit human override.
	// Low-risk messages to server-verified known contacts do not require the extra BEC checkbox.
	risk := strings.ToLower(strings.TrimSpace(pa.RiskLevel))
	if risk == "low" && strings.EqualFold(pa.Kind, "message") && !pa.RecipientVerified && s.isKnownMessageRecipient(ctx, userID, &pa) {
		pa.RecipientVerified = true
	}
	if (risk == "money_or_access" || !pa.RecipientVerified) && !verifiedOverride {
		return PreparedActionConfirmResult{}, httpx.New(http.StatusForbidden, "bec_verification_required",
			"Получатель или платёжный/доступный запрос не подтверждён по официальному каналу: подтвердите вручную с verifiedOverride")
	}

	executable := preparedActionExecutable(pa, s.d.SendTelegram != nil)
	pa.IdempotencyKey = key
	if !executable {
		// Honest draft approval (not falsely claiming external execution for support_ticket / calendar_invite / tracker_update / api_action).
		if verifiedOverride {
			pa.RecipientVerified = true
		}
		raw, _ := json.Marshal(&pa)
		res, err := s.d.DB.Exec(ctx, `UPDATE dot_messages
			SET card_action = ?, prepared_action_json = ?
			WHERE id = ? AND user_id = ?
			  AND COALESCE(card_action, '') NOT IN (?, ?, ?)
			  AND COALESCE(card_hidden, 0) = 0
			  AND COALESCE(prepared_action_json, '') <> ''`,
			CardActionPreparedApproved, string(raw), m.ID, userID,
			CardActionPreparedConfirmed, CardActionPreparedExecuting, CardActionPreparedApproved)
		if err != nil {
			return PreparedActionConfirmResult{}, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return s.confirmRaceFallback(ctx, userID, msgID, key)
		}
		return PreparedActionConfirmResult{
			MessageID:      m.ID,
			IdempotencyKey: key,
			Confirmed:      true,
			Executed:       false,
			Status:         CardActionPreparedApproved,
			PreparedAction: &pa,
		}, nil
	}

	// Executable Telegram send: atomically claim prepared_executing WITHOUT mutating RecipientVerified yet.
	res, err := s.d.DB.Exec(ctx, `UPDATE dot_messages
		SET card_action = ?
		WHERE id = ? AND user_id = ?
		  AND COALESCE(card_action, '') NOT IN (?, ?, ?)
		  AND COALESCE(card_hidden, 0) = 0
		  AND COALESCE(prepared_action_json, '') <> ''`,
		CardActionPreparedExecuting, m.ID, userID,
		CardActionPreparedConfirmed, CardActionPreparedExecuting, CardActionPreparedApproved)
	if err != nil {
		return PreparedActionConfirmResult{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return s.confirmRaceFallback(ctx, userID, msgID, key)
	}

	chatID, _ := pa.Payload["chatId"].(string)
	if err := s.d.SendTelegram(ctx, userID, strings.TrimSpace(chatID), pa.DraftBody); err != nil {
		// Mark failed without persisting RecipientVerified=true so retry still requires explicit verification.
		s.settlePrepared(ctx, m.ID, `UPDATE dot_messages SET card_action = ? WHERE id = ? AND user_id = ? AND card_action = ?`,
			CardActionPreparedFailed, m.ID, userID, CardActionPreparedExecuting)
		return PreparedActionConfirmResult{}, err
	}

	if verifiedOverride {
		pa.RecipientVerified = true
	}
	raw, _ := json.Marshal(&pa)
	s.settlePrepared(ctx, m.ID, `UPDATE dot_messages SET card_action = ?, prepared_action_json = ? WHERE id = ? AND user_id = ?`,
		CardActionPreparedConfirmed, string(raw), m.ID, userID)

	return PreparedActionConfirmResult{
		MessageID:      m.ID,
		IdempotencyKey: key,
		Confirmed:      true,
		Executed:       true,
		Status:         CardActionPreparedConfirmed,
		PreparedAction: &pa,
	}, nil
}

// settlePrepared takes a card out of «executing» once the send is over. The send may have used up the caller's time, or
// the person closed the page meanwhile: the outcome is written all the same, or the card stays there for good.
func (s *Service) settlePrepared(ctx context.Context, card, query string, args ...any) {
	var err error
	for range 3 {
		wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		_, err = s.d.DB.Exec(wctx, query, args...)
		cancel()
		if err == nil {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	s.d.Log.Error("dot: the outcome of a sent card is not written", "card", card, "error", err)
}

func (s *Service) confirmRaceFallback(ctx context.Context, userID, msgID, key string) (PreparedActionConfirmResult, error) {
	cur, gerr := s.getMessage(ctx, userID, msgID)
	if gerr == nil && (cur.CardAction == CardActionPreparedConfirmed || cur.CardAction == CardActionPreparedApproved) {
		return PreparedActionConfirmResult{
			MessageID:        cur.ID,
			IdempotencyKey:   key,
			AlreadyConfirmed: true,
			Confirmed:        true,
			Executed:         cur.CardAction == CardActionPreparedConfirmed,
			Status:           cur.CardAction,
			PreparedAction:   cur.PreparedAction,
		}, nil
	}
	return PreparedActionConfirmResult{}, httpx.New(http.StatusConflict, "card_obsolete", "Карточка обновилась до подтверждения")
}

func (s *Service) handleConfirmPreparedAction(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	// Only an interactive browser session (p.Token == nil) may confirm a prepared action — never an agent/CLI API token.
	if p == nil || p.Token != nil {
		return httpx.New(http.StatusForbidden, "human_session_required",
			"Подтверждать подготовленные действия может только человек в интерактивной сессии")
	}
	var in struct {
		IdempotencyKey   string `json:"idempotencyKey"`
		VerifiedOverride bool   `json:"verifiedOverride"`
	}
	_ = readJSON(r, &in)
	res, err := s.ConfirmPreparedAction(r.Context(), p.User.ID, r.PathValue("id"), in.IdempotencyKey, in.VerifiedOverride)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, res)
	return nil
}
