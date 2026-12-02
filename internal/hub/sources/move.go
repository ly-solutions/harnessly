package sources

import (
	"context"
	"errors"
	"net/http"

	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// ReasonManual is a binding the person moved by hand: the only way an exclusive connection moves (stage 5).
const ReasonManual = "manual"

// Move binds a person's managed connection to another machine of theirs, by hand (stage 5, the «Подключения» page): an
// exclusive connection waiting for its machine, or any other. The machine must be able to take it now (the owner's,
// online, speaking the protocol, meeting its requirements). The holder before it stops at its next word from the hub;
// an ack or exclusive connection starts there only after StartAfter.
func (s *Service) Move(ctx context.Context, by Caller, connection, machine string) (hubproto.Binding, error) {
	c, err := s.Connection(ctx, connection)
	if errors.Is(err, ErrNotFound) || (err == nil && (c.Owner != by.User || c.Scope != ScopeUser)) {
		return hubproto.Binding{}, httpx.New(http.StatusNotFound, hubproto.ConnNoConnection, "Нет такого подключения")
	}
	if err != nil {
		return hubproto.Binding{}, err
	}
	if !c.Managed {
		return hubproto.Binding{}, httpx.New(http.StatusConflict, "not_managed", "Подключение ведёт машина, а не хаб")
	}
	b, err := s.Binding(ctx, connection)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return hubproto.Binding{}, err
	}
	if b.Machine == machine {
		return s.bindingFor(ctx, connection, b.Epoch)
	}
	beats, err := s.beats(ctx)
	if err != nil {
		return hubproto.Binding{}, err
	}
	machines := map[string]*store.Machine{}
	get := func(id string) *store.Machine {
		if m, ok := machines[id]; ok {
			return m
		}
		m, err := s.db.S().MachineByID(ctx, id)
		if err != nil {
			machines[id] = nil
			return nil
		}
		machines[id] = &m
		return &m
	}
	if m := get(machine); m == nil || m.CreatedBy != c.Owner || !s.candidate(ctx, connRow{Connection: c, BindingRow: b}, machine, get, beats) {
		return hubproto.Binding{}, httpx.New(http.StatusConflict, "machine_unfit", "Эта машина сейчас не может вести подключение: она не на связи или ей чего-то не хватает")
	}
	return s.Bind(ctx, connection, machine, ReasonManual)
}

// bindingFor is the binding of a connection at its epoch, read now.
func (s *Service) bindingFor(ctx context.Context, connection string, epoch int64) (hubproto.Binding, error) {
	var out hubproto.Binding
	err := s.db.Tx(ctx, func(st store.Store) error {
		var err error
		out, err = s.bindingOf(ctx, st.Q(), connection, epoch)
		return err
	})
	return out, err
}
