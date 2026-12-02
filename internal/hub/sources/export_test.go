package sources

import (
	"context"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// SetStateForTest writes a source's cursor and memo as the hub keeps them (the memo sealed with its owner's key), as a
// state a cutover would have brought.
func (s *Service) SetStateForTest(ctx context.Context, source string, st hubproto.FrameState) error {
	var owner string
	if err := s.db.QueryRow(ctx, `SELECT c.owner_id FROM sources src JOIN connections c ON c.id = src.connection_id WHERE src.id = ?`, source).Scan(&owner); err != nil {
		return err
	}
	_, err := s.db.Exec(ctx, `UPDATE source_state SET cursor = ?, memo = ? WHERE source_id = ?`, st.Cursor, s.memo.seal(owner, source, st.Memo), source)
	return err
}
