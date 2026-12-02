package hlcli

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const mediaHelp = `harnessly media models                          available providers, model IDs and operations
harnessly media image|video|speech --provider ID --model ID TEXT
harnessly media transcribe|realtime --provider ID --model ID --input AUDIO
harnessly media status|wait ID                    read the job or wait for completion

A generation waits for the artifact or full transcription. Use --async to return a job ID
immediately. Options: --voice ID for speech, --seconds N, --ratio R and --resolution R
for video, --frame FILE and --last-frame FILE for images or video, --max-usd N, and --json.
`

const mediaPath = "/api/cli/media"

func (c *cli) media(args []string) error {
	if len(args) == 0 {
		return usageErr("choose a media command (harnessly help media)")
	}
	op := args[0]
	if op == "models" {
		if len(args) != 1 {
			return usageErr("media models takes no arguments")
		}
		raw, err := c.request("GET", mediaPath, url.Values{"catalog": {"1"}}, nil)
		if err != nil {
			return err
		}
		if c.json {
			c.out("%s\n", raw)
			return nil
		}
		var catalog struct {
			Models []struct{ Provider, Model, Operation, Unavailable string }
		}
		if err := json.Unmarshal(raw, &catalog); err != nil {
			return err
		}
		for _, m := range catalog.Models {
			if m.Unavailable != "" {
				c.out("%s\t%s\t%s\tunavailable: %s\n", m.Provider, m.Model, m.Operation, m.Unavailable)
			} else {
				c.out("%s\t%s\t%s\n", m.Provider, m.Model, m.Operation)
			}
		}
		return nil
	}
	if op == "status" || op == "wait" {
		if len(args) != 2 {
			return usageErr("media %s takes a job ID", op)
		}
		return c.mediaResult(args[1], op == "wait")
	}
	kinds := map[string]string{"image": "image", "video": "video", "speech": "audio", "transcribe": "transcript", "realtime": "audio"}
	kind, ok := kinds[op]
	if !ok {
		return usageErr("unknown media command %q", op)
	}
	async := false
	var rest []string
	for _, a := range args[1:] {
		if a == "--async" {
			async = true
		} else {
			rest = append(rest, a)
		}
	}
	names := map[string]string{}
	for _, k := range []string{"provider", "model", "input", "voice", "seconds", "ratio", "resolution", "frame", "last-frame", "max-usd"} {
		names[k] = k
	}
	f, err := parseFlags(rest, names)
	if err != nil {
		return err
	}
	if f.values["provider"] == "" || f.values["model"] == "" {
		return usageErr("select --provider and --model from harnessly media models")
	}
	body := map[string]any{"kind": kind, "operation": op, "provider": f.values["provider"], "model": f.values["model"], "prompt": strings.Join(f.pos, " ")}
	for _, k := range []string{"voice", "ratio", "resolution"} {
		if v := f.values[k]; v != "" {
			body[k] = v
		}
	}
	if v := f.values["input"]; v != "" {
		body["inputAudio"] = c.absPath(v)
	}
	var frames []string
	if f.values["last-frame"] != "" && f.values["frame"] == "" {
		return usageErr("--last-frame needs --frame")
	}
	for _, k := range []string{"frame", "last-frame"} {
		if path := f.values[k]; path != "" {
			if !strings.HasPrefix(path, "https://") {
				path = c.absPath(path)
			}
			frames = append(frames, path)
		}
	}
	if len(frames) > 0 {
		body["frames"] = frames
	}
	if v := f.values["seconds"]; v != "" {
		n, e := strconv.Atoi(v)
		if e != nil {
			return usageErr("--seconds must be a whole number")
		}
		body["seconds"] = n
	}
	if v := f.values["max-usd"]; v != "" {
		n, e := strconv.ParseFloat(v, 64)
		if e != nil || n <= 0 {
			return usageErr("--max-usd must be positive")
		}
		body["maxUsd"] = n
	}
	raw, err := c.request("POST", mediaPath, nil, body)
	if err != nil {
		return err
	}
	var start struct{ ID string }
	if json.Unmarshal(raw, &start) != nil || start.ID == "" {
		return fmt.Errorf("runtime returned no media job ID")
	}
	if async {
		if c.json {
			c.out("%s\n", raw)
		} else {
			c.out("%s\n", start.ID)
		}
		return nil
	}
	return c.mediaResult(start.ID, true)
}

func (c *cli) mediaResult(id string, wait bool) error {
	for {
		raw, err := c.request("GET", mediaPath, url.Values{"id": {id}}, nil)
		if err != nil {
			return err
		}
		var job struct {
			ID, State, Text, Error string
			Files                  []struct{ Path string }
		}
		if err := json.Unmarshal(raw, &job); err != nil {
			return err
		}
		if wait && (job.State == "queued" || job.State == "running") {
			time.Sleep(time.Second)
			continue
		}
		if c.json {
			c.out("%s\n", raw)
		} else {
			if job.Text != "" {
				c.out("%s\n", job.Text)
			}
			for _, f := range job.Files {
				c.out("%s\n", f.Path)
			}
			if job.Text == "" && len(job.Files) == 0 {
				c.out("%s %s\n", job.ID, job.State)
			}
		}
		if job.State == "failed" || job.State == "canceled" {
			return fail("%s", job.Error)
		}
		return nil
	}
}
