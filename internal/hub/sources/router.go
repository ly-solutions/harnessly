package sources

import (
	"context"
	"strings"
)

// Router says whom the events of an organization's connection go to: the template of the source routes each
// event by its facts to the members of a scope. A source no template knows has no recipients.
type Router interface {
	Recipients(ctx context.Context, source string, facts map[string]string) ([]string, error)
}

// UseRouter sets the router of the organizations' connections; nil journals none of their events.
func (s *Service) UseRouter(r Router) {
	s.mu.Lock()
	s.route = r
	s.mu.Unlock()
}

func (s *Service) router() Router {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.route
}

// ServiceOf is the service a connection is of, as a template names it: its catalog id (or custom-<slug>), else the
// connector's id; "" when the connection says neither.
func ServiceOf(c Connection) string {
	for _, k := range []string{"catalogId", "catalog", "connector"} {
		if v := strings.ToLower(strings.TrimSpace(c.Config[k])); v != "" {
			return v
		}
	}
	return ""
}

// OwnConnections lists a person's own connections (not an organization's), the managed first, then the oldest.
func (s *Service) OwnConnections(ctx context.Context, owner string) ([]Connection, error) {
	rows, err := s.db.Query(ctx, `SELECT `+connCols+` FROM connections WHERE owner_id = ? AND scope = ? ORDER BY managed DESC, created_at, id`, owner, ScopeUser)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Connection
	for rows.Next() {
		c, err := scanConnection(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// SetSourceEnabled switches a source on or off; off, it leaves its machine's binding at the next list.
func (s *Service) SetSourceEnabled(ctx context.Context, source string, on bool) error {
	res, err := s.db.Exec(ctx, `UPDATE sources SET enabled = ?, updated_at = ? WHERE id = ?`, boolInt(on), msNow(s), source)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SourceHealth is what the page of a template shows of one source: the machine that runs it, whether it waits for one,
// and the last error of its service.
type SourceHealth struct {
	Machine   string `json:"machine,omitempty"`
	Waiting   string `json:"waiting,omitempty"`
	LastError string `json:"lastError,omitempty"`
	LastOK    int64  `json:"lastOk,omitempty"`
	Seq       int64  `json:"seq"`
}

// Health reads a source's SourceHealth.
func (s *Service) Health(ctx context.Context, source string) (SourceHealth, error) {
	var h SourceHealth
	err := s.db.QueryRow(ctx, `SELECT COALESCE(b.machine_id, ''), COALESCE(b.waiting, ''), COALESCE(ss.last_error, ''), COALESCE(ss.last_ok, 0), COALESCE(ss.seq, 0)
		FROM sources src LEFT JOIN connection_bindings b ON b.connection_id = src.connection_id LEFT JOIN source_state ss ON ss.source_id = src.id
		WHERE src.id = ?`, source).Scan(&h.Machine, &h.Waiting, &h.LastError, &h.LastOK, &h.Seq)
	return h, err
}
