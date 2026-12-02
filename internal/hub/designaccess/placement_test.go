package designaccess

import (
	"context"
	"errors"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// where a project lives (on its owner's machine or in the hub) and which machines hold a copy of it.

// storeOn makes the rig's service one whose space library the hub's store keeps (only that matters here).
type storeOn struct{ Viewer }

type purgeLog struct{ purged []string }

func (p *purgeLog) WrittenByOthers(context.Context, store.Machine, string) (bool, error) {
	return false, nil
}
func (p *purgeLog) PurgeProject(_ context.Context, _ string, project string) error {
	p.purged = append(p.purged, project)
	return nil
}

func placementRig(t *testing.T, policy store.DesignPolicy) (*spaceRig, *purgeLog) {
	t.Helper()
	r := newSpaceRig(t, true)
	r.svc.policyDefault = policy
	r.svc.UseView(storeOn{})
	p := &purgeLog{}
	r.svc.UseFolders(p)
	return r, p
}

func shareWithMate(t *testing.T, r *spaceRig, id, role string) {
	t.Helper()
	if err := r.svc.write(context.Background(), r.owner, func(t *txn) error {
		if err := t.setTeam(id, r.ownerU.Email, levelNone); err != nil {
			return err
		}
		return t.grant(id, r.ownerU.Email, r.mateU.Email, role, ttl{none: true}, false)
	}); err != nil {
		t.Fatal(err)
	}
}

func codeOf(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func TestProjectOnTheMachineStaysWithItsOwner(t *testing.T) {
	ctx := context.Background()
	r, purged := placementRig(t, store.DesignPolicy{Placement: store.DesignOnMachine, Copies: store.DesignCopiesDemand})
	if done, err := r.svc.registerCreated(ctx, r.owner, "draft", r.ownerU.Email); err != nil || !done {
		t.Fatalf("registerCreated: %v %v", done, err)
	}
	shareWithMate(t, r, "draft", roleEdit)

	if g := mustView(t, r, r.owner)["draft"]; !g.See || !g.Own || !g.Local || g.Away {
		t.Fatalf("owner of a project on the machine: %+v", g)
	}
	// A grant made while the project is on the machine does not open it: nobody but the owner reads it.
	if g := mustView(t, r, r.mate)["draft"]; g.See || g.Edit {
		t.Fatalf("a mate sees a project kept on its owner's machine: %+v", g)
	}
	if holds, err := r.svc.StoreHolds(ctx, r.mate); err != nil || !holds {
		t.Fatalf("the space's machines must send only the listed projects: %v %v", holds, err)
	}
	if _, err := r.svc.PlacementOf(ctx, r.mateU, r.mate, "draft"); codeOf(err) != "not_found" {
		t.Fatalf("the mate is told about a project on the machine: %v", err)
	}
	if err := r.svc.SetPlacement(ctx, r.mateU, r.mate, "draft", store.DesignInHub); codeOf(err) != "not_found" && codeOf(err) != "forbidden" {
		t.Fatalf("a mate moves the owner's project: %v", err)
	}

	// Put in the hub: the mate reads it from there; with copies on demand its files come to the mate's machine only
	// once taken to work.
	if err := r.svc.SetPlacement(ctx, r.ownerU, r.owner, "draft", store.DesignInHub); err != nil {
		t.Fatal(err)
	}
	if g := mustView(t, r, r.mate)["draft"]; !g.See || !g.Edit || !g.Away || g.Local {
		t.Fatalf("mate of a project in the hub, copies on demand: %+v", g)
	}
	if g := mustView(t, r, r.owner)["draft"]; g.Away || g.Local {
		t.Fatalf("owner of a project in the hub: %+v", g)
	}
	if err := r.svc.TakeCopy(ctx, r.mateU, r.mate, "draft"); err != nil {
		t.Fatal(err)
	}
	if g := mustView(t, r, r.mate)["draft"]; g.Away {
		t.Fatalf("a project taken to work does not come to the machine: %+v", g)
	}
	if pl, err := r.svc.PlacementOf(ctx, r.mateU, r.mate, "draft"); err != nil || !pl.Taken || !pl.Copy || pl.CanMove || pl.Placement != store.DesignInHub {
		t.Fatalf("placement for the mate: %+v %v", pl, err)
	}
	// Another machine of the mate's space does not get it by the mate's taking.
	if g := mustView(t, r, r.stranger)["draft"]; g.See {
		t.Fatalf("a stranger sees it: %+v", g)
	}
	if err := r.svc.DropCopy(ctx, r.mateU, r.mate, "draft"); err != nil {
		t.Fatal(err)
	}
	if g := mustView(t, r, r.mate)["draft"]; !g.Away {
		t.Fatalf("a dropped copy stays: %+v", g)
	}

	// Back on the machine: the copies taken go, the hub's files are purged, the mate is closed out again.
	if err := r.svc.TakeCopy(ctx, r.mateU, r.mate, "draft"); err != nil {
		t.Fatal(err)
	}
	if err := r.svc.SetPlacement(ctx, r.ownerU, r.owner, "draft", store.DesignOnMachine); err != nil {
		t.Fatal(err)
	}
	if len(purged.purged) != 1 || purged.purged[0] != "draft" {
		t.Fatalf("purged: %v", purged.purged)
	}
	if g := mustView(t, r, r.mate)["draft"]; g.See {
		t.Fatalf("a project put back on the machine stays open: %+v", g)
	}
	tx, err := r.svc.read(ctx, r.mate)
	if err != nil {
		t.Fatal(err)
	}
	if taken, err := tx.copiesOf(r.mate.ID); err != nil || taken["draft"] {
		t.Fatalf("the copy taken survived the move back: %v %v", taken, err)
	}
}

func TestViewerDoesNotTakeACopy(t *testing.T) {
	ctx := context.Background()
	r, _ := placementRig(t, store.DesignPolicy{Placement: store.DesignInHub, Copies: store.DesignCopiesDemand})
	if _, err := r.svc.registerCreated(ctx, r.owner, "deck", r.ownerU.Email); err != nil {
		t.Fatal(err)
	}
	shareWithMate(t, r, "deck", roleView)
	if g := mustView(t, r, r.mate)["deck"]; !g.See || g.Edit || !g.Away || g.Local {
		t.Fatalf("a viewer of a project in the hub: %+v", g)
	}
	if err := r.svc.TakeCopy(ctx, r.mateU, r.mate, "deck"); codeOf(err) != "forbidden" {
		t.Fatalf("a viewer took a copy: %v", err)
	}
	if holds, err := r.svc.StoreHolds(ctx, r.owner); err != nil || holds {
		t.Fatalf("a space with every project in the hub holds: %v %v", holds, err)
	}
}

func TestOldWayKeepsEveryProjectInTheHubAndOnEveryMachine(t *testing.T) {
	ctx := context.Background()
	r, _ := placementRig(t, store.DesignPolicy{})
	if _, err := r.svc.registerCreated(ctx, r.owner, "old", r.ownerU.Email); err != nil {
		t.Fatal(err)
	}
	shareWithMate(t, r, "old", roleView)
	if g := mustView(t, r, r.mate)["old"]; !g.See || g.Away || g.Local {
		t.Fatalf("the hub's old way: %+v", g)
	}
	tx, err := r.svc.read(ctx, r.owner)
	if err != nil {
		t.Fatal(err)
	}
	if p, err := tx.getProject("old", false); err != nil || p == nil || p.Placement != store.DesignInHub {
		t.Fatalf("placement of a new project, the old way: %+v %v", p, err)
	}
}

func TestOrganizationSetsTheDefault(t *testing.T) {
	ctx := context.Background()
	r, _ := placementRig(t, store.DesignPolicy{Placement: store.DesignInHub, Copies: store.DesignCopiesAuto})
	st := r.db.S()
	o := &store.Org{Slug: "acme", Name: "Acme", DesignPolicy: store.DesignPolicy{Placement: store.DesignOnMachine}}
	if err := st.CreateOrg(ctx, o); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSpaceOrg(ctx, r.owner.SpaceID, o.ID); err != nil {
		t.Fatal(err)
	}
	if got := r.svc.Policy(ctx, r.owner.SpaceID); got.Placement != store.DesignOnMachine || got.Copies != store.DesignCopiesAuto {
		t.Fatalf("policy: %+v", got)
	}
	if _, err := r.svc.registerCreated(ctx, r.owner, "fresh", r.ownerU.Email); err != nil {
		t.Fatal(err)
	}
	if g := mustView(t, r, r.owner)["fresh"]; !g.Local {
		t.Fatalf("a new project of an organization that keeps them on the machine: %+v", g)
	}
	back, err := st.OrgByID(ctx, o.ID)
	if err != nil || back.DesignPolicy != (store.DesignPolicy{Placement: store.DesignOnMachine}) {
		t.Fatalf("the organization's rule read back: %+v %v", back.DesignPolicy, err)
	}
}
