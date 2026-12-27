package dot

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"runtime"
)

// noted takes the answer of a write nobody can retry (a line of history, a figure beside the case): its error does not
// stop the caller, and does not go unseen either. The write's error is the last of its results.
func (s *Service) noted(results ...any) {
	err, _ := results[len(results)-1].(error)
	if err == nil || errors.Is(err, context.Canceled) {
		return
	}
	_, file, line, _ := runtime.Caller(1)
	s.d.Log.Warn("dot: a write failed", "at", filepath.Base(file), "line", line, "error", err)
}

// orNone tells a lookup that found nothing, which is an answer, from one that failed.
func orNone(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}
