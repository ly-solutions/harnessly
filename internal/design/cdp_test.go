package design

import (
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

// pipeBrowser is a browser on a pipe that says only what the test makes it say.
func pipeBrowser(t *testing.T) (p *cdpPipe, asked *json.Decoder, say func(string)) {
	t.Helper()
	fromUs, toBrowser := io.Pipe()
	toUs, fromBrowser := io.Pipe()
	p = newCDPPipe(toBrowser, toUs)
	t.Cleanup(func() {
		p.close(errCDPClosed)
		_ = fromBrowser.Close()
		_ = fromUs.Close()
	})
	return p, json.NewDecoder(noNULs{fromUs}), func(s string) {
		if _, err := fromBrowser.Write(append([]byte(s), 0)); err != nil {
			t.Error(err)
		}
	}
}

// noNULs reads the messages without what parts them.
type noNULs struct{ r io.Reader }

func (n noNULs) Read(b []byte) (int, error) {
	k, err := n.r.Read(b)
	for i := range b[:k] {
		if b[i] == 0 {
			b[i] = '\n'
		}
	}
	return k, err
}

func TestCDPBrowserThatDoesNotReadHoldsUpNobody(t *testing.T) {
	// Nothing reads the pipe: the first message is never written to its end.
	p, _, _ := pipeBrowser(t)
	for range 2 {
		began := time.Now()
		if _, err := p.sendLong("Page.navigate", nil, "s", 50*time.Millisecond); !errors.Is(err, errCDPTimeout) || time.Since(began) > 5*time.Second {
			t.Fatalf("after %s: %v", time.Since(began), err)
		}
	}
	ch := p.post("Runtime.evaluate", nil, "s")
	closed := make(chan struct{})
	go func() {
		p.close(errCDPClosed)
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("the pipe could not be closed")
	}
	if a := <-ch; !errors.Is(a.err, errCDPClosed) {
		t.Errorf("a call that waited = %v", a.err)
	}
}

func TestCDPCrashedPageEndsItsCalls(t *testing.T) {
	p, asked, say := pipeBrowser(t)
	next := func() (m struct {
		ID        int
		Method    string
		Params    map[string]any
		SessionID string
	}) {
		if err := asked.Decode(&m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	mine, other := p.post("Runtime.evaluate", nil, "s"), p.post("Runtime.evaluate", nil, "other")
	next()
	id := next().ID
	say(`{"method":"Inspector.targetCrashed","sessionId":"s","params":{}}`)
	if a := <-mine; !errors.Is(a.err, errCDPTargetGone) {
		t.Errorf("the call to the crashed page = %v", a.err)
	}
	// A later call to it is not left waiting either; the page beside it is alive.
	if a := <-p.post("Page.captureScreenshot", nil, "s"); !errors.Is(a.err, errCDPTargetGone) {
		t.Errorf("a call after the crash = %v", a.err)
	}
	say(`{"id":` + jsJSON(id) + `,"result":{"ok":true}}`)
	if a := <-other; a.err != nil || a.result["ok"] != true {
		t.Errorf("the other page = %+v", a)
	}
	// The next page it opens brings the tab back.
	again := p.post("Page.navigate", nil, "s")
	say(`{"id":` + jsJSON(next().ID) + `,"result":{}}`)
	if a := <-again; a.err != nil {
		t.Errorf("a page opened after the crash = %v", a.err)
	}
	gone := p.post("Runtime.evaluate", nil, "s")
	next()
	say(`{"method":"Target.detachedFromTarget","params":{"sessionId":"s"}}`)
	if a := <-gone; !errors.Is(a.err, errCDPTargetGone) {
		t.Errorf("the call to a closed tab = %v", a.err)
	}
}

func TestCDPAnswersDialogsAndReadsWhatItCan(t *testing.T) {
	p, asked, say := pipeBrowser(t)
	for kind, want := range map[string]bool{"alert": true, "beforeunload": true, "confirm": false, "prompt": false} {
		go say(`{"method":"Page.javascriptDialogOpening","sessionId":"s","params":{"type":"` + kind + `"}}`)
		var m struct {
			ID        int
			Method    string
			Params    map[string]any
			SessionID string
		}
		if err := asked.Decode(&m); err != nil {
			t.Fatal(err)
		}
		if m.Method != "Page.handleJavaScriptDialog" || m.SessionID != "s" || m.Params["accept"] != want {
			t.Errorf("%s: %+v", kind, m)
		}
		say(`{"id":` + jsJSON(m.ID) + `,"result":{}}`)
	}
	ch := p.post("Runtime.evaluate", nil, "s")
	var m struct{ ID int }
	if err := asked.Decode(&m); err != nil {
		t.Fatal(err)
	}
	say(`{"id":` + jsJSON(m.ID) + `,"result":"not an object"}`)
	if a := <-ch; a.err == nil || !strings.Contains(a.err.Error(), "Runtime.evaluate") {
		t.Errorf("an answer of another shape = %+v", a)
	}
}
