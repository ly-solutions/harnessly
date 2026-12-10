package dot

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotreport"
	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// WatcherScheduleSpec unifies cron / one-shot / interval schedules inside dot_watchers.
type WatcherScheduleSpec struct {
	Cron        string `json:"cron,omitempty"`        // 5-field cron in TZ
	At          string `json:"at,omitempty"`          // RFC3339 one-shot timestamp
	Every       string `json:"every,omitempty"`       // Go duration e.g. "2h", "30m"
	TZ          string `json:"tz,omitempty"`          // IANA timezone, default Europe/Moscow
	Words       string `json:"words,omitempty"`       // human-readable schedule
	Misfire     string `json:"misfire,omitempty"`     // skip (default) | run_once | run_all
	Concurrency string `json:"concurrency,omitempty"` // skip_if_running (default) | queue | replace
}

// WatcherSlotKey builds the DST-safe, multi-replica idempotency key (watcher_id, slot_utc).
func WatcherSlotKey(watcherID string, slot time.Time) string {
	return strings.TrimSpace(watcherID) + ":" + slot.UTC().Truncate(time.Minute).Format("2006-01-02T15:04Z")
}

// EnvelopeArtifact links heavy content (markdown report, HTML artifact, Mermaid, generated image, widget) by ref,
// keeping the strict JSON envelope tiny and avoiding JSON-escaped longform prose.
type EnvelopeArtifact struct {
	Kind    string `json:"kind"` // md | html | image | mermaid | widget
	Ref     string `json:"ref"`
	Title   string `json:"title,omitempty"`
	Caption string `json:"caption,omitempty"`
	Status  string `json:"status,omitempty"` // ready | pending | unavailable
}

// RoutineEnvelope is the strict, compact JSON envelope returned by routine/watcher runs.
type RoutineEnvelope struct {
	SchemaKind   string                     `json:"schemaKind,omitempty"`
	Status       string                     `json:"status"` // ok | partial | data_unavailable | failed
	ErrorCode    string                     `json:"errorCode,omitempty"`
	Summary      string                     `json:"summary"`
	Wake         bool                       `json:"wake"`
	EvidenceRefs []string                   `json:"evidenceRefs,omitempty"`
	DataGaps     []string                   `json:"dataGaps,omitempty"`
	Artifacts    []EnvelopeArtifact         `json:"artifacts,omitempty"`
	Actions      []dotreport.PreparedAction `json:"actions,omitempty"`
	Data         json.RawMessage            `json:"data,omitempty"`
}

// RunEvidence is one hub-recorded trusted tool read (or read failure) inside a run.
// Strict digests cite evidenceRef IDs; the hub derives sourceUrl and data_unavailable deterministically.
type RunEvidence struct {
	ID          string `json:"id"`
	RunID       string `json:"runId"`
	UserID      string `json:"userId,omitempty"`
	SourceKind  string `json:"sourceKind"`
	SourceURL   string `json:"sourceUrl,omitempty"`
	ToolName    string `json:"toolName,omitempty"`
	Status      string `json:"status"` // ok | error | timeout | signin
	Summary     string `json:"summary,omitempty"`
	PayloadJSON string `json:"payloadJson,omitempty"`
	ObservedAt  int64  `json:"observedAt"`
}

// RecordRunEvidence stores a trusted source read (or failure) in dot_run_evidence for deterministic verification.
func (s *Service) RecordRunEvidence(ctx context.Context, ev RunEvidence) (RunEvidence, error) {
	if s.d.DB == nil || strings.TrimSpace(ev.RunID) == "" || strings.TrimSpace(ev.UserID) == "" {
		return RunEvidence{}, httpx.Invalid("evidence", "runId и userId обязательны")
	}
	if strings.TrimSpace(ev.ID) == "" {
		ev.ID = newID("ev")
	}
	if ev.Status == "" {
		ev.Status = "ok"
	}
	if ev.ObservedAt == 0 {
		ev.ObservedAt = store.Ms(s.d.Now())
	}
	_, err := s.d.DB.Exec(ctx, `INSERT INTO dot_run_evidence (id, run_id, user_id, source_kind, source_url, tool_name, status, summary, payload_json, observed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET status = excluded.status, summary = excluded.summary, payload_json = excluded.payload_json, observed_at = excluded.observed_at`,
		ev.ID, ev.RunID, ev.UserID, clip(ev.SourceKind, 60), clip(ev.SourceURL, 500), clip(ev.ToolName, 120),
		clip(ev.Status, 32), clip(ev.Summary, 400), ev.PayloadJSON, ev.ObservedAt)
	return ev, err
}

// ListRunEvidence returns all hub-recorded evidence entries for a run owned by userID.
func (s *Service) ListRunEvidence(ctx context.Context, userID, runID string) ([]RunEvidence, error) {
	if s.d.DB == nil || userID == "" || runID == "" {
		return nil, nil
	}
	rows, err := s.d.DB.Query(ctx, `SELECT id, run_id, user_id, source_kind, source_url, tool_name, status, summary, payload_json, observed_at
		FROM dot_run_evidence WHERE user_id = ? AND run_id = ? ORDER BY observed_at ASC`, userID, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RunEvidence{}
	for rows.Next() {
		var ev RunEvidence
		if err := rows.Scan(&ev.ID, &ev.RunID, &ev.UserID, &ev.SourceKind, &ev.SourceURL, &ev.ToolName, &ev.Status, &ev.Summary, &ev.PayloadJSON, &ev.ObservedAt); err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

// ValidateRoutineEnvelope checks a run's RoutineEnvelope against schema constraints and the hub's Evidence Registry.
// Returns a slice of human-readable validation problems (empty == valid).
func ValidateRoutineEnvelope(env RoutineEnvelope, expectedSchemaKind string, registry []RunEvidence) []string {
	var probs []string
	st := strings.ToLower(strings.TrimSpace(env.Status))
	switch st {
	case "ok", "partial", "data_unavailable", "failed":
	default:
		probs = append(probs, "status должен быть ok, partial, data_unavailable или failed")
	}
	sumRunes := len([]rune(strings.TrimSpace(env.Summary)))
	if sumRunes == 0 && env.Wake {
		probs = append(probs, "summary обязателен при wake=true")
	}
	if sumRunes > 320 {
		probs = append(probs, "summary слишком длинный (>320 символов): вынеси детали в artifacts или data")
	}
	if expectedSchemaKind != "" && env.SchemaKind != "" && !strings.EqualFold(expectedSchemaKind, env.SchemaKind) {
		probs = append(probs, "schemaKind не совпадает с ожидаемой схемой "+expectedSchemaKind)
	}

	// Evidence Registry grounding: every cited evidenceRef MUST exist in this run's hub registry (blocks fabricated refs).
	byID := map[string]RunEvidence{}
	failedReads := 0
	for _, ev := range registry {
		byID[ev.ID] = ev
		if ev.Status != "ok" {
			failedReads++
		}
	}
	for _, ref := range env.EvidenceRefs {
		if _, ok := byID[strings.TrimSpace(ref)]; !ok {
			probs = append(probs, "неизвестная ссылка доказательства evidenceRef: "+ref)
		}
	}
	// Strict zero-hallucination guard: if trusted reads failed in a strict ops/metrics digest, dataGaps MUST NOT be empty.
	kind := strings.ToLower(firstNonEmpty(env.SchemaKind, expectedSchemaKind))
	if (kind == "tech_ops_digest" || kind == "metrics_digest") && failedReads > 0 && len(env.DataGaps) == 0 && st == "ok" {
		probs = append(probs, "часть источников не ответила, но status=ok и dataGaps пуст — укажи пробелы данных")
	}
	for _, a := range env.Artifacts {
		ak := strings.ToLower(strings.TrimSpace(a.Kind))
		if ak != "md" && ak != "html" && ak != "image" && ak != "mermaid" && ak != "widget" {
			probs = append(probs, "неизвестный тип артефакта: "+a.Kind)
		}
		if strings.TrimSpace(a.Ref) == "" && a.Status != "unavailable" {
			probs = append(probs, "у артефакта "+a.Kind+" отсутствует ref")
		}
	}
	return probs
}

// RoutineStyleSpec is a reusable built-in style/skill preset for routines & digests.
type RoutineStyleSpec struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Category        string   `json:"category"` // digest | ops | research | learning | action
	Methodology     string   `json:"methodology"`
	SchemaKind      string   `json:"schemaKind"`
	DefaultTier     string   `json:"defaultTier"` // fast | balanced | strong
	SupportsZeroLLM bool     `json:"supportsZeroLlm,omitempty"`
	Rules           []string `json:"rules"`
	ExamplePreview  string   `json:"examplePreview"`
}

// RoutineStyleCatalog returns the 10 curated built-in style presets (5 core + 5 extended from Neon/Sol/Opus review).
func RoutineStyleCatalog() []RoutineStyleSpec {
	return []RoutineStyleSpec{
		{
			ID:          "digest-smart-brevity",
			Name:        "Smart Brevity + BLUF (Новости / Executive)",
			Category:    "digest",
			Methodology: "Axios Smart Brevity + Bottom Line Up Front",
			SchemaKind:  "smart_brevity_digest",
			DefaultTier: "fast",
			Rules: []string{
				"Заголовок каждого пункта <=6 слов.",
				"1-е предложение — BLUF (главный вывод без вводных).",
				"Блок «Почему важно» (1-2 предложения) + 2-4 буллета с жирным лидом и ссылкой.",
				"Не больше 1 чёткого CTA на весь выпуск; минус 40-50% воды.",
			},
			ExamplePreview: "PostgreSQL 18 ускорил seq-scan в 2.4x. Почему важно: снизит нагрузку на аналитические отчёты без смены железа.",
		},
		{
			ID:          "digest-tech-ops",
			Name:        "SRE / Системный дайджест (Zero-Hallucination)",
			Category:    "ops",
			Methodology: "Zero-Hallucination SRE Tech Ops Digest",
			SchemaKind:  "tech_ops_digest",
			DefaultTier: "fast",
			Rules: []string{
				"Никаких выдуманных цифр: каждая метрика привязана к evidenceRef / sourceUrl.",
				"Строго разделяй Факт и Гипотезу в каждом инциденте.",
				"Если источник недоступен (503/timeout/SIGNIN) — ставь data_unavailable и пиши в dataGaps.",
				"Запрещены оценочные прилагательные («огромный», «героически»); время в МСК/ISO.",
			},
			ExamplePreview: "pg-main-data: 96.4% (прогноз 40м, 4 рестарта). PostHog: [Нет данных — 503]. Откат PR-4921 в 10:05 UTC.",
		},
		{
			ID:          "digest-learning",
			Name:        "Учебный микродайджест (Feynman + Spaced Repetition)",
			Category:    "learning",
			Methodology: "Microlearning + Feynman Technique + 1/7/21d Spaced Repetition",
			SchemaKind:  "learning_digest",
			DefaultTier: "fast",
			Rules: []string{
				"Ровно 1 атомарная концепция за выпуск (чтение <=3 мин).",
				"Структура: Крючок (1 фраза) -> Механизм (<=3 буллета без жаргона) -> Микро-действие на 2 мин -> Вопрос Фейнмана.",
				"В память рутины записывать дату повторения (+1д, +7д, +21д).",
			},
			ExamplePreview: "Left-Alignment KV-Cache: статический префикс в начале промпта даёт 70-85% кэш-хит. Микро-шаг: проверь позицию timestamp.",
		},
		{
			ID:          "digest-metrics",
			Name:        "Бизнес и продуктовые KPI (Lakehouse + PostHog)",
			Category:    "digest",
			Methodology: "Data-Driven KPI Brief with baseline delta",
			SchemaKind:  "metrics_digest",
			DefaultTier: "fast",
			Rules: []string{
				"Таблица Метрика | Сейчас | Прошлый период | Δ% с указанием источника.",
				"Назвать 1 главный драйвер изменения, 1 риск и 1 действие с владельцем.",
				"Недоступный источник ([SIGNIN]) -> status=data_unavailable, без догадок.",
			},
			ExamplePreview: "Оборот: 14.2M ₽ (+10.9% к прошлой неделе). Конверсия: 3.1% (-0.7 п.п., iOS Safari 502). CRM: [Нет данных].",
		},
		{
			ID:              "cron-action",
			Name:            "Координация и напоминания (Action-First / 0-LLM)",
			Category:        "action",
			Methodology:     "Zero-LLM reminder or Last-Mile preparedAction",
			SchemaKind:      "cron_action",
			DefaultTier:     "fast",
			SupportsZeroLLM: true,
			Rules: []string{
				"Для простого напоминания по расписанию использовать 0-LLM notify/remind без вызова агента.",
				"Если нужен шаг вовне — отдать готовый preparedAction с payload.chatId и requiresConfirm=true.",
				"1-2 строки факта без воды.",
			},
			ExamplePreview: "Баскет на чт 20:00 набрал 4 голоса — подготовил сообщение администратору зала, жми отправить.",
		},
		{
			ID:          "deep-research",
			Name:        "Глубокий ресёрч + Артефакт",
			Category:    "research",
			Methodology: "Envelope + Linked HTML/Markdown Decision Artifact",
			SchemaKind:  "research_artifact",
			DefaultTier: "strong",
			Rules: []string{
				"Короткий вывод (<=280 символов) в конверте + полноценная матрица сравнения и аргументы в артефакте.",
				"Явно фиксировать допущения, компромиссы и пробелы источников.",
			},
			ExamplePreview: "Сравнил 3 архитектуры планировщика: рекомендую PG SKIP LOCKED (0 новых сервисов, безопасно на 2 подах).",
		},
		{
			ID:          "market-radar",
			Name:        "Радар рынка и конкурентов (Diff-формат)",
			Category:    "research",
			Methodology: "Delta-Only Competitive Radar",
			SchemaKind:  "smart_brevity_digest",
			DefaultTier: "fast",
			Rules: []string{
				"Показывать только то, что изменилось с прошлого выпуска (с опорой на memory).",
				"Формат: Изменение -> Угроза / Шанс -> Реакция.",
			},
			ExamplePreview: "Конкурент X снизил цену на 20% в тарифе Pro. Шанс: усилить наш bundle-оффер до конца месяца.",
		},
		{
			ID:          "weekly-reflection",
			Name:        "Еженедельное ретро (План -> Факт -> Фокус)",
			Category:    "digest",
			Methodology: "Founder / Lead Weekly Reflection",
			SchemaKind:  "smart_brevity_digest",
			DefaultTier: "balanced",
			Rules: []string{
				"Сверять план недели по трекеру и календарю с реальным фактом.",
				"Выделить: что закрыто, что съело время, и 3 главных фокуса следующей недели.",
			},
			ExamplePreview: "Закрыто 6 из 8 задач спринта. Главный пожиратель времени: 9ч на созвоны без повестки. Фокус на неделю: 3 пункта.",
		},
		{
			ID:          "visual-explainer",
			Name:        "Визуальный разбор (Mermaid + Иллюстрация)",
			Category:    "learning",
			Methodology: "Visual-First Concept Explainer",
			SchemaKind:  "learning_digest",
			DefaultTier: "balanced",
			Rules: []string{
				"Обязателен визуальный слот: Mermaid-диаграмма и/или imageBrief для асинхронной генерации картинки.",
				"К визуалу — ровно 3 коротких тезиса простыми словами.",
			},
			ExamplePreview: "Схема потока KV-Cache + промпт инфографики 16:9 + 3 тезиса о том, как сэкономить 70% входных токенов.",
		},
		{
			ID:          "prep-brief",
			Name:        "Бриф перед встречей (за 30 мин)",
			Category:    "action",
			Methodology: "Event-Driven Pre-Meeting Context Brief",
			SchemaKind:  "smart_brevity_digest",
			DefaultTier: "fast",
			Rules: []string{
				"Срабатывает за 30 мин до встречи из календаря.",
				"Собрать: кто участник, открытые обещания/долги, последняя переписка, 2 острых вопроса на встречу.",
			},
			ExamplePreview: "Через 30 мин 1-on-1 с техлидом: открыт вопрос сроков релиза (15 дек vs 22 янв). 2 вопроса к встрече.",
		},
	}
}

func (s *Service) handleListRoutineStyles(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"styles": RoutineStyleCatalog()})
	return nil
}

func (s *Service) handleListRunEvidence(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	items, err := s.ListRunEvidence(r.Context(), p.User.ID, r.PathValue("id"))
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"evidence": items})
	return nil
}

// UpdateWatcherUnifiedConfig updates schedule, memory, styleSkill, outputSchema, modelChain, and notifyWhen on a watcher.
func (s *Service) UpdateWatcherUnifiedConfig(ctx context.Context, userID, watcherID string, cfg struct {
	Schedule     *WatcherScheduleSpec `json:"schedule,omitempty"`
	Memory       *string              `json:"memory,omitempty"`
	StyleSkill   *string              `json:"styleSkill,omitempty"`
	OutputSchema json.RawMessage      `json:"outputSchema,omitempty"`
	ModelChain   *ModelChainPolicy    `json:"modelChain,omitempty"`
	NotifyWhen   *string              `json:"notifyWhen,omitempty"`
	NextFireAt   *int64               `json:"nextFireAt,omitempty"`
}) error {
	if s.d.DB == nil || userID == "" || watcherID == "" {
		return httpx.Invalid("watcherId", "watcherId обязателен")
	}
	var sets []string
	var args []any
	if cfg.Schedule != nil {
		b, _ := json.Marshal(cfg.Schedule)
		sets = append(sets, "schedule_json = ?")
		args = append(args, string(b))
	}
	if cfg.Memory != nil {
		sets = append(sets, "memory_text = ?")
		args = append(args, *cfg.Memory)
	}
	if cfg.StyleSkill != nil {
		sets = append(sets, "style_skill = ?")
		args = append(args, strings.TrimSpace(*cfg.StyleSkill))
	}
	if len(cfg.OutputSchema) > 0 {
		sets = append(sets, "output_schema_json = ?")
		args = append(args, string(cfg.OutputSchema))
	}
	if cfg.ModelChain != nil {
		b, _ := json.Marshal(cfg.ModelChain)
		sets = append(sets, "model_chain_json = ?")
		args = append(args, string(b))
	}
	if cfg.NotifyWhen != nil {
		nw := strings.ToLower(strings.TrimSpace(*cfg.NotifyWhen))
		if nw != "" && nw != "anomaly" && nw != "changed" && nw != "always" {
			return httpx.Invalid("notifyWhen", "notifyWhen должен быть anomaly, changed или always")
		}
		sets = append(sets, "notify_when = ?")
		args = append(args, nw)
	}
	if cfg.NextFireAt != nil {
		sets = append(sets, "next_fire_at = ?")
		args = append(args, *cfg.NextFireAt)
	}
	if len(sets) == 0 {
		return nil
	}
	sets = append(sets, "updated_at = ?")
	args = append(args, store.Ms(s.d.Now()), watcherID, userID)
	res, err := s.d.DB.Exec(ctx, `UPDATE dot_watchers SET `+strings.Join(sets, ", ")+` WHERE id = ? AND user_id = ?`, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return httpx.New(http.StatusNotFound, "watcher_not_found", "Наблюдатель не найден")
	}
	return nil
}

func (s *Service) handleUpdateWatcherSchedule(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var in struct {
		Schedule     *WatcherScheduleSpec `json:"schedule,omitempty"`
		Memory       *string              `json:"memory,omitempty"`
		StyleSkill   *string              `json:"styleSkill,omitempty"`
		OutputSchema json.RawMessage      `json:"outputSchema,omitempty"`
		ModelChain   *ModelChainPolicy    `json:"modelChain,omitempty"`
		NotifyWhen   *string              `json:"notifyWhen,omitempty"`
		NextFireAt   *int64               `json:"nextFireAt,omitempty"`
	}
	if err := readJSON(r, &in); err != nil {
		return err
	}
	if in.ModelChain != nil && (p == nil || p.Token != nil) {
		return httpx.New(http.StatusForbidden, "human_session_required",
			"Менять цепочку моделей наблюдателя может только человек в интерактивной сессии")
	}
	if err := s.UpdateWatcherUnifiedConfig(r.Context(), p.User.ID, r.PathValue("id"), in); err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
	return nil
}
