package hlcli

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os/signal"
	"syscall"
	"time"
)

// `harnessly design export`: one page of a project as one HTML file that opens anywhere, or the project as a
// zip, made by the project's own exporters and handed to the person in the chat (deliver) unless --no-deliver.

const designExportPath = "/api/cli/design/export"

// exportPoll is how often the export is asked about; exportWait how long it is waited for.
var (
	exportPoll = time.Second
	exportWait = 10 * time.Minute
)

type exportAnswer struct {
	Job struct {
		ID       string  `json:"id"`
		State    string  `json:"state"`
		Error    *string `json:"error"`
		Note     string  `json:"note"`
		Slide    int     `json:"slide"`
		Slides   int     `json:"slides"`
		Canceled bool    `json:"canceled"`
	} `json:"job"`
	Path string `json:"path"`
}

func (c *cli) designExport(args []string) error {
	args, on := switches(args, "zip", "all", "no-deliver")
	f, err := parseFlags(args, map[string]string{"cancel": "cancel"})
	if err != nil {
		return err
	}
	if id := f.values["cancel"]; id != "" {
		if len(f.pos) != 1 || len(on) > 0 {
			return usageErr("design export <project> --cancel <export>")
		}
		job, err := c.cancelExport(f.pos[0], id, "")
		if err != nil {
			return err
		}
		if !job.Job.Canceled {
			return usageErr("export %s had already ended (%s)", id, job.Job.State)
		}
		c.out("export %s is stopped\n", id)
		return nil
	}
	format := "html"
	switch {
	case on["all"]:
		format = "bundle"
	case on["zip"]:
		format = "zip"
	}
	if len(f.pos) < 1 || len(f.pos) > 2 || (format == "html") != (len(f.pos) == 2) {
		return usageErr("design export <project> <page> | design export <project> --zip|--all [--no-deliver] | design export <project> --cancel <export>")
	}
	// The export may be one the person's page waits for too: the command leaves it under a name of its own.
	waiter := rand.Text()
	body := map[string]any{"project": f.pos[0], "format": format, "waiter": waiter}
	if len(f.pos) == 2 {
		body["page"] = f.pos[1]
	}
	raw, err := c.request(http.MethodPost, designExportPath, nil, body)
	if err != nil {
		return err
	}
	var out exportAnswer
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	// Beside the path, not in it: a script reads only the path.
	say := func(format string, a ...any) { _, _ = fmt.Fprintf(c.errOut(), format, a...) }
	if out.Path == "" && (out.Job.State == "queued" || out.Job.State == "running") {
		say("export %s has started; Ctrl-C or \"design export %s --cancel %s\" stops it\n", out.Job.ID, f.pos[0], out.Job.ID)
	}
	// Whoever stops the command stops the export, unless somebody else waits for its file.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	deadline, slide := time.Now().Add(exportWait), 0
	for out.Path == "" {
		switch out.Job.State {
		case "failed":
			msg := "the export failed"
			if out.Job.Error != nil {
				msg = *out.Job.Error
			}
			return usageErr("%s", msg)
		case "done":
			if out.Path == "" {
				return usageErr("the export is done but its file is gone")
			}
		}
		if out.Job.Slide != slide && out.Job.Slides > 0 {
			slide = out.Job.Slide
			say("slide %d of %d\n", slide, out.Job.Slides)
		}
		if time.Now().After(deadline) {
			_, _ = c.cancelExport(f.pos[0], out.Job.ID, waiter)
			return usageErr("the export did not finish in %s", exportWait)
		}
		select {
		case <-time.After(exportPoll):
		case <-ctx.Done():
			if left, err := c.cancelExport(f.pos[0], out.Job.ID, waiter); err == nil && (left.Job.State == "queued" || left.Job.State == "running") {
				return usageErr("the export goes on: somebody else waits for it")
			}
			return usageErr("the export is stopped")
		}
		raw, err = c.request(http.MethodGet, designExportPath, url.Values{"project": {f.pos[0]}, "job": {out.Job.ID}, "waiter": {waiter}}, nil)
		if err != nil {
			return err
		}
		out = exportAnswer{}
		if err := json.Unmarshal(raw, &out); err != nil {
			return err
		}
	}
	if out.Job.Note != "" {
		say("note: %s\n", out.Job.Note)
	}
	if on["no-deliver"] || c.session() == "" {
		c.out("%s\n", out.Path)
		return nil
	}
	return c.deliver([]string{out.Path})
}

// cancelExport stops an export and answers it as it is then; a waiter stops it only when nobody else waits for it.
func (c *cli) cancelExport(project, id, waiter string) (out exportAnswer, err error) {
	body := map[string]any{"project": project, "job": id, "cancel": true}
	if waiter != "" {
		body["waiter"] = waiter
	}
	raw, err := c.request(http.MethodPost, designExportPath, nil, body)
	if err == nil {
		err = json.Unmarshal(raw, &out)
	}
	return out, err
}
