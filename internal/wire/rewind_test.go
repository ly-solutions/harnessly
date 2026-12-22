package wire_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/wire"
)

type planSource struct {
	files *wire.RewindFiles
	err   error
	left  time.Duration
}

func (p *planSource) Plan(ctx context.Context, _, entryID string) (wire.RewindPlan, error) {
	end, _ := ctx.Deadline()
	p.left = time.Until(end)
	return wire.RewindPlan{EntryID: entryID, Turns: 2, Files: p.files}, p.err
}

func (p *planSource) Rewound(context.Context, string, int) (wire.TurnsPage, error) {
	return wire.TurnsPage{}, nil
}

// A page that does not know files=wait shows nothing but the refusal of a plan, so it never gets one for the folder:
// the plan of the conversation alone, in the shape and the time it knows.
func TestRewindPlanRoute(t *testing.T) {
	src := &planSource{}
	srv := &wire.Server{Rewind: src, Limits: wire.DefaultLimits, NotFound: func(err error) bool { return errors.Is(err, errGone) }}
	path := "/api/v2/conversations/" + openConv + "/rewind?entryId=c:3f1d2a9e-7c41-4b8e-9a51-0d6c2b7e8f10%230"
	for name, c := range map[string]struct {
		err  error
		code string
	}{
		"slow folder":    {&wire.RewindFilesError{Err: context.DeadlineExceeded}, "timeout"},
		"too many files": {&wire.RewindFilesError{Err: wire.ErrRewindTooManyFiles}, "unsupported"},
		"git failed":     {&wire.RewindFilesError{Err: errors.New("git ls-files")}, "internal"},
	} {
		src.err = c.err
		code, res := meCall(t, srv, "GET", path, "")
		if files, has := res["files"]; code != 200 || res["turns"] != 2.0 || !has || files != nil {
			t.Errorf("%s, an older page: %d %v", name, code, res)
		}
		if budget := time.Duration(wire.DefaultLimits.CmdBudgetMs) * time.Millisecond; src.left > budget {
			t.Errorf("%s: an older page gives up before %v", name, src.left)
		}
		if _, res := meCall(t, srv, "GET", path+"&files=wait", ""); res["r"] != "refused" || res["code"] != c.code {
			t.Errorf("%s: %v, want refused %s", name, res, c.code)
		}
		if src.left < 40*time.Second {
			t.Errorf("%s: only %v for a page that waits", name, src.left)
		}
	}
	src.err = errGone
	if code, _ := meCall(t, srv, "GET", path, ""); code != 404 {
		t.Errorf("no such message: %d", code)
	}
	src.err, src.files = nil, &wire.RewindFiles{At: 1, Changes: []wire.RewindChange{{Path: "a", Change: wire.FileChanged}}}
	for _, p := range []string{path, path + "&files=wait"} {
		if code, res := meCall(t, srv, "GET", p, ""); code != 200 || res["files"] == nil {
			t.Errorf("%s: %d %v", p, code, res)
		}
	}
}
