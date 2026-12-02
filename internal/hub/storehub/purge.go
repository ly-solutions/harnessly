package storehub

import (
	"context"
	"errors"
	"math"

	"github.com/ly-solutions/harnessly/internal/filestore"
)

// PurgeProject removes a design project's files from the space's store: its folder in the design library,
// its cover and the pictures of its boards. It is what putting a project back on its owner's machine does; the
// machines that held a copy only of the hub's lose it as the store stops showing it to them. The owner file stays: it
// names the owner, which the hub keeps for a project on a machine too.
func (s *Store) PurgeProject(ctx context.Context, spaceID, project string) error {
	if !filestore.SafeRel(project) {
		return filestore.ErrBadRequest
	}
	var errs []error
	design, err := s.DesignRoom(ctx, spaceID)
	if err != nil {
		return err
	}
	errs = append(errs, purgeUnder(ctx, design, project+"/", project+"/"+filestore.OwnerFile))
	if covers, err := s.CoversRoom(ctx, spaceID); err != nil {
		errs = append(errs, err)
	} else if cur, err := covers.Current(ctx, filestore.CoverPath(project)); err != nil {
		errs = append(errs, err)
	} else if cur != nil && !cur.Deleted {
		errs = append(errs, purgeOne(ctx, covers, *cur))
	}
	if thumbs, err := s.ThumbsRoom(ctx, spaceID); err != nil {
		errs = append(errs, err)
	} else {
		errs = append(errs, purgeUnder(ctx, thumbs, project+"/", ""))
	}
	s.forgetViews(spaceID)
	return errors.Join(errs...)
}

func purgeUnder(ctx context.Context, room *filestore.Store, prefix, keep string) error {
	snap, err := room.Snapshot(ctx, prefix, math.MaxInt64)
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range snap.Entries {
		if e.Path == keep {
			continue
		}
		errs = append(errs, purgeOne(ctx, room, e))
	}
	return errors.Join(errs...)
}

func purgeOne(ctx context.Context, room *filestore.Store, e filestore.Entry) error {
	_, conflict, err := room.Commit(ctx, filestore.CommitRequest{Path: e.Path, Base: e.Rev, Deleted: true, Author: "hub"}, "hub")
	if err == nil && conflict {
		// Written meanwhile: the newest revision goes too.
		cur, err := room.Current(ctx, e.Path)
		if err != nil || cur == nil || cur.Deleted {
			return err
		}
		_, _, err = room.Commit(ctx, filestore.CommitRequest{Path: e.Path, Base: cur.Rev, Deleted: true, Author: "hub"}, "hub")
		return err
	}
	return err
}
