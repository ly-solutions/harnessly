package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/config"
	"github.com/ly-solutions/harnessly/internal/hub/dot"
)

func runRecovery(ctx context.Context, args []string, lookup func(string) (string, bool), stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("postfilter-recovery", flag.ContinueOnError)
	fs.SetOutput(stderr)
	owner := fs.String("user", "", "exact owner ID")
	from := fs.String("from", "", "inclusive RFC3339 start")
	until := fs.String("until", "", "exclusive RFC3339 end")
	id := fs.String("apply-run", "", "enqueue this single proven unstarted run (default: read-only)")
	dry := fs.Bool("dry-run", false, "explicitly forbid changes")
	if fs.Parse(args) != nil {
		return 2
	}
	start, e1 := time.Parse(time.RFC3339, *from)
	end, e2 := time.Parse(time.RFC3339, *until)
	if *owner == "" || e1 != nil || e2 != nil || !start.Before(end) || fs.NArg() != 0 || (*dry && *id != "") {
		fs.Usage()
		return 2
	}
	cfg, err := config.Load(lookup)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	db, err := connectDB(ctx, cfg, slog.Default())
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer db.Close()
	out, err := dot.ReconcileRecovery(ctx, db, *owner, start, end, *id)
	if err == nil {
		err = json.NewEncoder(stdout).Encode(out)
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}
