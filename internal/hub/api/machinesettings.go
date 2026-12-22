package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// settingsPerMinute bounds the requests of one machine: it asks every couple of minutes and after a change.
const settingsPerMinute = 120

// agentSettings is POST /agent/settings: the settings of harnessly a person set on a machine go to all of their machines
// (docs/hub/settings-sync.md). The machine proves itself with its key over the body; whose settings they are the hub
// decides alone, as with the memory: the owner of the machine who accepted its keys, while they are a member of its
// space. A request that writes says whom it means, so what was set for the owner before is refused, not kept for the next.
func (h *Hub) agentSettings(w http.ResponseWriter, r *http.Request) error {
	raw, err := io.ReadAll(io.LimitReader(r.Body, hubproto.MaxSettingsBody+1))
	if err != nil {
		return httpx.Invalid("body", "Не удалось прочитать запрос")
	}
	if len(raw) > hubproto.MaxSettingsBody {
		return httpx.New(http.StatusRequestEntityTooLarge, "too_large", "Слишком большой запрос")
	}
	m, err := h.Dialer.AdmitSettings(r, raw)
	if err != nil {
		return err
	}
	if ok, _ := h.limiter.Allow("settings:"+m.ID, settingsPerMinute, time.Minute); !ok {
		return httpx.New(http.StatusTooManyRequests, "rate_limited", "Слишком много запросов")
	}
	noOwner := httpx.New(http.StatusForbidden, hubproto.CodeSettingsNoOwner, "У машины нет владельца, чьи настройки можно синхронизировать")
	if m.CreatedBy == "" || m.SpaceID == "" {
		return noOwner
	}
	ctx := r.Context()
	if role, err := h.db.S().Role(ctx, m.SpaceID, m.CreatedBy); err != nil || role == "" {
		return noOwner
	}
	owner, err := h.db.S().UserByID(ctx, m.CreatedBy)
	if err != nil {
		return err
	}
	var in hubproto.SettingsSync
	if json.Unmarshal(raw, &in) != nil || len(in.Set) > hubproto.MaxSettings {
		return httpx.Invalid("body", "Некорректный запрос")
	}
	if in.Person == "" && len(in.Set) > 0 {
		return httpx.Invalid("for", "Не сказано, чьи это настройки")
	}
	if in.Person != "" && in.Person != hubproto.PersonTag(m.CreatedBy) {
		return errPersonChanged
	}
	for _, v := range in.Set {
		if !v.OK() {
			return httpx.Invalid("set", "Не настройка: "+v.Key)
		}
	}
	now := time.Now()
	if h.Dialer.Now != nil {
		now = h.Dialer.Now()
	}
	for _, v := range in.Set {
		// A clock that is ahead must not win over every later change of the other machines.
		v.At = min(v.At, now.UnixMilli())
		kept, err := h.db.S().SetMachineSetting(ctx, m.CreatedBy, store.MachineSetting{Name: v.Key, Value: v.Value, SetAt: v.At, MachineID: m.ID}, hubproto.MaxSettings)
		if errors.Is(err, store.ErrSettingsFull) {
			return httpx.New(http.StatusUnprocessableEntity, "settings_full", "Слишком много настроек")
		}
		if err != nil {
			return err
		}
		if !kept {
			continue
		}
		// Who changed what for every machine of the person; the value itself stays out of the journal.
		sp, err := h.db.S().SpaceByID(ctx, m.SpaceID)
		if err == nil {
			err = h.db.S().AddAudit(ctx, &store.AuditEvent{OrgID: sp.OrgID, SpaceID: sp.ID, ActorID: m.CreatedBy,
				ScopeKind: store.ScopeTenant, ScopeID: sp.ID, Action: "settings.write", TargetKind: "setting", TargetID: v.Key,
				After: mustJSON(map[string]string{"machine": m.ID}), At: now.UTC()})
		}
		if err != nil {
			h.log.Warn("settings: journal not written", "machine", m.ID, "setting", v.Key, "err", err)
		}
	}
	list, err := h.db.S().MachineSettings(ctx, m.CreatedBy)
	if err != nil {
		return err
	}
	out := hubproto.SettingsKept{Person: hubproto.PersonTag(m.CreatedBy), Account: hubproto.AccountTag(owner.Email), Settings: make([]hubproto.SettingValue, 0, len(list))}
	before, since := m.Before()
	if out.Handed = before != ""; since != nil {
		out.Since = since.UnixMilli()
	}
	for _, v := range list {
		out.Settings = append(out.Settings, hubproto.SettingValue{Key: v.Name, Value: v.Value, At: v.SetAt, Machine: v.Machine})
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}
