package tgaccount

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
)

func TestFolderPin(t *testing.T) {
	in := instance(t, nil, nil)
	anchor := &tg.InputPeerChannel{ChannelID: 7, AccessHash: 77}
	target := &tg.InputPeerUser{UserID: 8, AccessHash: 88}
	other := &tg.InputPeerChat{ChatID: 9}
	f := &tg.DialogFilter{ID: 3, Title: tg.TextWithEntities{Text: "Work"}, Groups: true, ExcludeMuted: true, ExcludeArchived: true, TitleNoanimate: true,
		PinnedPeers: []tg.InputPeerClass{other, anchor}, IncludePeers: []tg.InputPeerClass{&tg.InputPeerChat{ChatID: 2}, target, &tg.InputPeerChat{ChatID: 3}}, ExcludePeers: []tg.InputPeerClass{&tg.InputPeerUser{UserID: 4}}}
	f.SetColor(0)
	f.SetEmoticon("⭐")
	all := &tg.MessagesDialogFilters{Filters: []tg.DialogFilterClass{&tg.DialogFilterDefault{}, f, &tg.DialogFilter{ID: 4, PinnedPeers: []tg.InputPeerClass{&tg.InputPeerUser{UserID: 7}}}}}
	writes, reads := 0, 0
	fake := &fakeTG{handle: func(req bin.Encoder) (bin.Encoder, error) {
		switch r := req.(type) {
		case *tg.MessagesGetDialogFiltersRequest:
			reads++
			return all, nil
		case *tg.MessagesUpdateDialogFilterRequest:
			writes++
			got, ok := r.GetFilter()
			want := *f
			want.PinnedPeers = []tg.InputPeerClass{other, anchor, target}
			want.IncludePeers = []tg.InputPeerClass{f.IncludePeers[0], f.IncludePeers[2]}
			if !ok || r.ID != 3 || !reflect.DeepEqual(got, &want) {
				t.Fatalf("unexpected replacement %#v", got)
			}
			all.Filters[1] = got
			return &tg.BoolTrue{}, nil
		}
		t.Fatalf("unexpected RPC %T", req)
		return nil, nil
	}}
	live(t, in, fake)
	c := accountConn{}
	args := map[string]string{"anchor": "tg:-1000000000007"}
	out, err := c.Read(t.Context(), in, "folders", args)
	if err != nil || !strings.Contains(out.Data, "folder=3") || strings.Contains(out.Data, "folder=4") || !strings.Contains(out.Data, "pinned=-9,-1000000000007") {
		t.Fatal(out, err)
	}
	args["chat"] = "8"
	out, err = c.Act(t.Context(), in, "pin-chat", args)
	if err != nil || !strings.Contains(out.Text, "verified") || reads != 4 || writes != 1 {
		t.Fatal(out, err, reads, writes)
	}
	args["folder"] = "3"
	out, err = c.Act(t.Context(), in, "pin-chat", args)
	if err != nil || !strings.Contains(out.Text, "already") || writes != 1 {
		t.Fatal(out, err, writes)
	}
}

func TestFolderGuards(t *testing.T) {
	for _, args := range []map[string]string{{}, {"chat": "2"}, {"chat": "@title", "folder": "3"}, {"chat": "1", "folder": "1"}, {"chat": "1", "anchor": "0"}, {"chat": "1", "anchor": "2", "folder": "Work"}, {"chat": "1", "folder": "3", "anchor": ""}} {
		if _, err := parseFolderQuery(args, true); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
	for _, mode := range []string{"ambiguous", "missing", "excluded", "shared", "changed", "false", "timeout", "mismatch", "unavailable"} {
		t.Run(mode, func(t *testing.T) {
			in := instance(t, nil, nil)
			pins := []tg.InputPeerClass{&tg.InputPeerChat{ChatID: 5}}
			f := &tg.DialogFilter{ID: 3, PinnedPeers: pins}
			all := &tg.MessagesDialogFilters{Filters: []tg.DialogFilterClass{f, &tg.DialogFilterChatlist{ID: 4, PinnedPeers: pins}}}
			args := map[string]string{"chat": "-6", "anchor": "-5", "folder": "3"}
			want := 0
			switch mode {
			case "ambiguous":
				delete(args, "folder")
			case "missing":
				args["anchor"] = "-8"
			case "excluded":
				f.ExcludePeers = []tg.InputPeerClass{&tg.InputPeerChat{ChatID: 6}}
			case "shared":
				args["folder"] = "4"
			case "changed":
			default:
				want = 1
				delete(args, "anchor")
			}
			writes, reads := 0, 0
			live(t, in, &fakeTG{handle: func(req bin.Encoder) (bin.Encoder, error) {
				switch req.(type) {
				case *tg.MessagesGetDialogFiltersRequest:
					reads++
					if mode == "changed" && reads == 2 {
						f.Bots = true
					}
					if mode == "unavailable" && writes > 0 {
						return nil, errors.New("offline")
					}
					return all, nil
				case *tg.MessagesUpdateDialogFilterRequest:
					writes++
					if mode == "false" {
						return &tg.BoolFalse{}, nil
					}
					if mode == "timeout" {
						return nil, errors.New("offline")
					}
					return &tg.BoolTrue{}, nil
				}
				t.Fatalf("unexpected RPC %T", req)
				return nil, nil
			}})
			if _, err := (accountConn{}).Act(t.Context(), in, "pin-chat", args); err == nil || writes != want {
				t.Fatal(err, writes)
			}
		})
	}
}
