package tgaccount

import (
	"bytes"
	"context"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"

	"github.com/ly-solutions/harnessly/internal/connectors"
)

type folderQuery struct {
	folder       int
	anchor, chat int64
}

func parseFolderQuery(args map[string]string, write bool) (folderQuery, error) {
	var q folderQuery
	for key, raw := range args {
		if key != "anchor" && (!write || (key != "folder" && key != "chat")) {
			return q, connectors.Sayf("unexpected folder argument %q", key)
		}
		v := strings.TrimSpace(raw)
		if key != "folder" {
			v = strings.TrimPrefix(v, "tg:")
		}
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil || id == 0 || strings.HasPrefix(v, "+") || id == -channelBase || id == -1<<63 {
			return q, connectors.Sayf("%s requires an exact numeric ID", key)
		}
		switch key {
		case "folder":
			if id < 2 || id > 1<<31-1 {
				return q, connectors.Sayf("use a custom folder ID from folders")
			}
			q.folder = int(id)
		case "anchor":
			q.anchor = id
		case "chat":
			q.chat = id
		}
	}
	if write && (q.chat == 0 || q.folder == 0 && q.anchor == 0) {
		return q, connectors.Sayf("pin-chat needs chat and folder or anchor")
	}
	return q, nil
}

type chatFolder interface {
	GetID() int
	GetTitle() tg.TextWithEntities
	GetPinnedPeers() []tg.InputPeerClass
}

func folderPeerID(p tg.InputPeerClass) int64 {
	switch p := p.(type) {
	case *tg.InputPeerUser:
		return markUser(p.UserID)
	case *tg.InputPeerChat:
		return markChat(p.ChatID)
	case *tg.InputPeerChannel:
		return markChannel(p.ChannelID)
	case *tg.InputPeerUserFromMessage:
		return markUser(p.UserID)
	case *tg.InputPeerChannelFromMessage:
		return markChannel(p.ChannelID)
	}
	return 0
}

func folderIndex(peers []tg.InputPeerClass, id int64) int {
	return slices.IndexFunc(peers, func(p tg.InputPeerClass) bool { return folderPeerID(p) == id })
}

func matchingFolders(ctx context.Context, api *tg.Client, q folderQuery) ([]chatFolder, error) {
	all, err := api.MessagesGetDialogFilters(ctx)
	if err != nil {
		return nil, err
	}
	var matches []chatFolder
	for _, filter := range all.Filters {
		f, ok := filter.(chatFolder)
		if !ok || f.GetID() < 2 || q.folder != 0 && f.GetID() != q.folder {
			continue
		}
		if q.anchor != 0 && folderIndex(f.GetPinnedPeers(), q.anchor) < 0 {
			continue
		}
		matches = append(matches, f)
	}
	return matches, nil
}

func describeFolders(fs []chatFolder) connectors.Result {
	var b strings.Builder
	for _, f := range fs {
		_, shared := f.(*tg.DialogFilterChatlist)
		fmt.Fprintf(&b, "folder=%d title=%q shared=%t pinned=", f.GetID(), f.GetTitle().Text, shared)
		for i, p := range f.GetPinnedPeers() {
			if i > 0 {
				b.WriteByte(',')
			}
			if id := folderPeerID(p); id != 0 {
				fmt.Fprint(&b, id)
			} else {
				b.WriteString("unknown")
			}
		}
		b.WriteByte('\n')
	}
	return connectors.Result{Text: fmt.Sprintf("%d matching custom folders", len(fs)), Data: b.String(), From: "Telegram folders"}
}

// Telegram replaces a whole filter. Serialize local writers through verification.
var folderWrites sync.Mutex

func actPinChat(ctx context.Context, in connectors.Instance, args map[string]string) (connectors.Result, error) {
	return folderOperation(ctx, in, args, true)
}

func folderOperation(ctx context.Context, in connectors.Instance, args map[string]string, write bool) (connectors.Result, error) {
	q, err := parseFolderQuery(args, write)
	if err != nil {
		return connectors.Result{}, err
	}
	if write {
		folderWrites.Lock()
		defer folderWrites.Unlock()
	}
	// Only use the running source. Never start a second client for folder operations.
	livesMu.Lock()
	api := lives[in.ID]
	livesMu.Unlock()
	if api == nil {
		return connectors.Result{}, connectors.Sayf("the Telegram source must be running for folder operations")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	fs, err := matchingFolders(ctx, api, q)
	if err != nil {
		return connectors.Result{}, said(err)
	}
	if !write {
		return describeFolders(fs), nil
	}
	if len(fs) != 1 {
		return connectors.Result{}, connectors.Sayf("expected one matching folder, got %d. Check folders and specify folder ID", len(fs))
	}
	f, ok := fs[0].(*tg.DialogFilter)
	if !ok {
		return connectors.Result{}, connectors.Sayf("shared folders are read-only here")
	}
	if folderIndex(f.ExcludePeers, q.chat) >= 0 {
		return connectors.Result{}, connectors.Sayf("chat explicitly excluded from folder")
	}
	if folderIndex(f.PinnedPeers, q.chat) >= 0 {
		return connectors.Result{Text: fmt.Sprintf("chat=%d already pinned in folder=%d", q.chat, f.ID)}, nil
	}

	// Move an explicit inclusion to pins. Telegram keeps these lists disjoint.
	next := *f
	var peer tg.InputPeerClass
	if i := folderIndex(f.IncludePeers, q.chat); i >= 0 {
		peer = f.IncludePeers[i]
		next.IncludePeers = slices.Delete(slices.Clone(f.IncludePeers), i, i+1)
	} else {
		peer, _, err = peerOrDialogs(ctx, api, bookOf(in), q.chat)
		if err != nil {
			return connectors.Result{}, said(err)
		}
	}
	next.PinnedPeers = append(slices.Clone(f.PinnedPeers), peer)
	var expected bin.Buffer
	if err := next.Encode(&expected); err != nil {
		return connectors.Result{}, said(err)
	}
	// Peer discovery can take several pages. Recheck the selection and snapshot
	// before replacing it, since Telegram offers no conditional filter update.
	current, err := matchingFolders(ctx, api, q)
	if err != nil {
		return connectors.Result{}, said(err)
	}
	if len(current) != 1 || !reflect.DeepEqual(f, current[0]) {
		return connectors.Result{}, connectors.Sayf("folder selection or contents changed, check folders again")
	}
	req := &tg.MessagesUpdateDialogFilterRequest{ID: f.ID}
	req.SetFilter(&next)
	accepted, err := api.MessagesUpdateDialogFilter(ctx, req)
	if err != nil {
		return connectors.Result{}, connectors.Sayf("pin-chat unconfirmed, check folders before retrying: %v", said(err))
	}
	if !accepted {
		return connectors.Result{}, connectors.Sayf("Telegram refused the folder update")
	}
	q.folder = f.ID
	after, err := matchingFolders(ctx, api, q)
	if err != nil {
		return connectors.Result{}, connectors.Sayf("folder update accepted but unverified, check folders: %v", said(err))
	}
	if len(after) == 1 {
		var actual bin.Buffer
		if got, ok := after[0].(*tg.DialogFilter); ok && got.Encode(&actual) == nil && bytes.Equal(expected.Buf, actual.Buf) {
			return connectors.Result{Text: fmt.Sprintf("verified chat=%d pinned in folder=%d", q.chat, f.ID)}, nil
		}
	}
	return connectors.Result{}, connectors.Sayf("folder update accepted but readback differs, check folders before retrying")
}
