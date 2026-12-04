package sources

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// PublishLocal keeps a machine's own connection in the hub with its keys left on the machine (HRN-1873,
// docs/hub/sources.md «Подключения машины для других машин»): its own MCP server or API, a tracker or a wiki. The hub
// stores only its name and what it is there; the connection is pinned to that machine (requires machine:<it>), so no
// other machine ever holds it, a call while it is off is refused as offline, and no same-named account elsewhere stands
// in for it. The holder publishes the tools itself, as for any held connection. Asking again answers the same id.
func (s *Service) PublishLocal(ctx context.Context, by Caller, in hubproto.PublishLocal) (string, error) {
	normal := s.localTools != nil && s.localTools(ctx, by)
	scoutOnly := !normal && in.Kind == hubproto.LocalMCP && s.scoutLocal != nil && s.scoutLocal(ctx, by)
	if !normal && !scoutOnly {
		return "", httpx.New(http.StatusForbidden, "local_tools_off", "Подключения машины для других машин выключены")
	}
	if by.User == "" || by.Machine == "" {
		return "", httpx.New(http.StatusForbidden, "cutover_no_owner", "У машины нет владельца, которому отдать подключение")
	}
	in.Origin, in.Name = strings.TrimSpace(in.Origin), strings.TrimSpace(in.Name)
	if in.Origin == "" || len(in.Origin) > 100 || (in.Kind != hubproto.LocalMCP && in.Kind != hubproto.LocalConn) {
		return "", httpx.Invalid("publish", "Подключение без id или вида (mcp, conn)")
	}
	if in.Name == "" {
		in.Name = in.Origin
	}
	if len(in.Name) > 200 {
		in.Name = in.Name[:200]
	}
	conns, err := s.OwnConnections(ctx, by.User)
	if err != nil {
		return "", err
	}
	var c *Connection
	for i, x := range conns {
		if x.Origin == by.Machine && x.Config[hubproto.ConfigLocal] == in.Kind && x.Config[hubproto.ConfigOriginID] == in.Origin {
			c = &conns[i]
			break
		}
	}
	revision := ""
	if in.AuthRevision > 0 {
		revision = strconv.FormatInt(in.AuthRevision, 10)
	}
	const localAuthRevision = "local_auth_revision"
	mode := ""
	if scoutOnly {
		mode = "yes"
	}
	if c == nil && scoutOnly {
		// The same MCP server on the person's next machine is not another connection: three of each made
		// Dot scout it three times, poll it three times and answer «more than one account matches». The first
		// machine's stays the one.
		if twin := scoutTwin(conns, by.Machine, in.Name, ""); twin != nil {
			return twin.ID, nil
		}
	}
	if c == nil {
		sp, _ := s.db.S().MachineByID(ctx, by.Machine)
		made, err := s.CreateConnection(ctx, Connection{Owner: by.User, Space: sp.SpaceID, Kind: "mcp", Name: in.Name,
			Config: map[string]string{
				hubproto.ConfigLocal:        in.Kind,
				localAuthRevision:           revision,
				configScoutOnly:             mode,
				hubproto.ConfigOriginID:     in.Origin,
				hubproto.ConfigLocalAccount: "account:" + in.Kind + ":" + in.Origin,
			},
			Requires:    []string{hubproto.LocalToolsCap, "machine:" + by.Machine},
			SourceClass: hubproto.ClassExclusive, Origin: by.Machine, Managed: true})
		if err != nil {
			return "", err
		}
		c = &made
	} else if c.Name != in.Name || !c.Managed || revision != "" && revision != c.Config[localAuthRevision] || mode != c.Config[configScoutOnly] {
		if revision != "" {
			c.Config[localAuthRevision] = revision
		}
		c.Config[configScoutOnly] = mode
		cfg, _ := json.Marshal(c.Config)
		if _, err := s.db.Exec(ctx, `UPDATE connections SET name = ?, config = ?, managed = 1, version = version + 1, updated_at = ? WHERE id = ?`,
			in.Name, string(cfg), msNow(s), c.ID); err != nil {
			return "", err
		}
	}
	b, err := s.Binding(ctx, c.ID)
	if err != nil {
		return "", err
	}
	if b.Machine != by.Machine {
		if _, err := s.Bind(ctx, c.ID, by.Machine, CutoverReason); err != nil {
			return "", err
		}
	}
	return c.ID, nil
}

// scoutTwin is the person's first scout-only connection of the same name from another machine than machine (and not
// the connection except), or nil.
func scoutTwin(conns []Connection, machine, name, except string) *Connection {
	var first *Connection
	for i, x := range conns {
		if x.ID == except || x.Origin == machine || x.Name != name || x.Config[configScoutOnly] != "yes" {
			continue
		}
		if first == nil || x.CreatedAt.Before(first.CreatedAt) || x.CreatedAt.Equal(first.CreatedAt) && x.ID < first.ID {
			first = &conns[i]
		}
	}
	return first
}

// ScoutTwinOf is the earlier scout-only connection of the same name that c repeats from another machine:
// Dot scouts only the first, so a server is polled once however many of the person's machines have it.
func (s *Service) ScoutTwinOf(ctx context.Context, c Connection) string {
	if c.Config[configScoutOnly] != "yes" || c.Owner == "" {
		return ""
	}
	conns, err := s.OwnConnections(ctx, c.Owner)
	if err != nil {
		return ""
	}
	twin := scoutTwin(conns, c.Origin, c.Name, c.ID)
	if twin == nil || !twin.CreatedAt.Before(c.CreatedAt) && !(twin.CreatedAt.Equal(c.CreatedAt) && twin.ID < c.ID) {
		return ""
	}
	return twin.ID
}
