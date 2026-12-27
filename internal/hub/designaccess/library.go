package designaccess

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/filestore"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/thumbnail"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// The person's library from the hub's store, for the page while their machine is off or slow:
// GET <platform api>/design/store-library under any machine of the space the person may open (it only names the
// space). The projects are the ones the person has a role in, as design access has it, in the shape the machine's
// v2 library gives them (wire.DesignArtifact); the shelves are the person's own layout file in `.folders/`. What only
// the machine knows — the library server's port, the chats that drew a project, the agents and claims on it, its
// pins — is not there, and `missing` names it; the checks and the format's release come from the records.

// LibraryItem is a project of a space's library as the store has it at its newest revision (Rev).
type LibraryItem struct {
	ID        string
	Title     string
	UpdatedAt int64 // ms
	Kind      string
	Boards    []LibraryBoard
	Rev       int64
}

// LibraryBoard is a board of a listed project.
type LibraryBoard struct {
	DefaultDevice string `json:"defaultDevice,omitempty"`
	Title         string `json:"title"`
	Path          string `json:"path"`
	// W and H are the board's own size when the project says it: the render worker draws its picture at it.
	W int `json:"w,omitempty"`
	H int `json:"h,omitempty"`
}

// Coverer is the part of a Viewer that gives the cover pictures kept in the store (designview.View).
type Coverer interface {
	// CoverVersions are the projects of the space that have a cover, each with the cover's sha.
	CoverVersions(ctx context.Context, spaceID string) (map[string]string, error)
	// Cover is a project's cover, at most limit bytes; nil when there is none.
	Cover(ctx context.Context, spaceID, project string, limit int64) ([]byte, error)
}

const storeCoverPath = "/design/store-cover"

// maxCover caps a cover the hub serves.
const maxCover = 1 << 20

// coverURL is where the library points a project's cover: a route of the hub under the same access as the library.
func coverURL(project, sha string) string {
	return "/api/platform" + storeCoverPath + "?project=" + project + "&v=" + sha[:12]
}

// Librarian is the part of a Viewer that lists a space's library (designview.View).
type Librarian interface {
	// Library lists the projects named of the space's library that the store has files of, newest first.
	Library(ctx context.Context, spaceID string, ids []string) ([]LibraryItem, error)
	// ReadFile is a file of the library at its newest revision, at most limit bytes; nil when there is none.
	ReadFile(ctx context.Context, spaceID, rel string, limit int64) ([]byte, error)
}

type storeOwner struct {
	Name string `json:"name"`
	Me   bool   `json:"me"`
}

type storeArtifact struct {
	ID string `json:"id"`
	// CardKey names the copy of a project another machine holds (cardkey.go); empty for the asking machine's own.
	CardKey      string         `json:"cardKey,omitempty"`
	Title        string         `json:"title"`
	UpdatedAt    int64          `json:"updatedAt"`
	Kind         string         `json:"kind"`
	Pinned       bool           `json:"pinned"`
	Cover        *string        `json:"cover"`
	ProjectPath  string         `json:"projectPath"`
	Boards       []LibraryBoard `json:"boards"`
	Convs        []string       `json:"convs"`
	Owner        *storeOwner    `json:"owner,omitempty"`
	Role         string         `json:"role,omitempty"`
	AccessSource string         `json:"accessSource,omitempty"`
	AccessUntil  *time.Time     `json:"accessUntil,omitempty"`
	// WorkMachine is the machine whose folder holds the working copy.
	WorkMachine string `json:"workMachine,omitempty"`
	// Placement is "machine" for a project kept on its owner's machine; absent, it lives in the hub.
	Placement string `json:"placement,omitempty"`
	// Away: the project's files are not on the machine the page asks through (copies on demand); «Взять в работу»
	// brings them, and the page reads it from the hub meanwhile. Taken: it was taken to work on that machine.
	Away  bool `json:"away,omitempty"`
	Taken bool `json:"taken,omitempty"`
	// Check and Release are what the working copy's machine last said of the project in its record, in the
	// machine's shape: the card shows them with the machine off.
	Check   *filestore.RecordCheck   `json:"check,omitempty"`
	Release *filestore.RecordRelease `json:"release,omitempty"`
}

type storeFolder struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Parent string `json:"parent"`
}

type storeLayout struct {
	Folders []storeFolder     `json:"folders"`
	Placed  map[string]string `json:"placed"`
	Systems map[string]any    `json:"systems"`
}

type storeLibrary struct {
	MetadataOnly bool            `json:"metadataOnly,omitempty"`
	Artifacts    []storeArtifact `json:"artifacts"`
	Layout       storeLayout     `json:"layout"`
	// Missing is what the store cannot tell, the machine's alone.
	Missing []string `json:"missing"`
}

// libraryMissing: the library server (its port and the boards' pages), the chats, the agents and claims, the pins. The
// checks and the format's release come from the projects' records.
var libraryMissing = []string{"server", "chats", "agents", "pins"}

const storeLibraryPath = "/design/store-library"

var folderIDRe = regexp.MustCompile(`^f-[0-9a-f]{8}$`)

// layoutKey names a person's layout file in .folders/ as the runtime does (internal/design/folders.go).
func layoutKey(email string) string {
	sum := sha256.Sum256([]byte("person:" + normEmail(email)))
	return hex.EncodeToString(sum[:16])
}

func (s *Service) libraryRoute(w http.ResponseWriter, r *http.Request, u store.User, m store.Machine) error {
	out, err := s.storeLibraryOf(r.Context(), u, m, wire.CapsOf(r).DesignKey)
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	httpx.WriteJSONFor(w, r, http.StatusOK, out)
	return nil
}

// storeLibraryOf is the person's library and shelves as the hub's store has them (the store-library answer).
func (s *Service) storeLibraryOf(ctx context.Context, u store.User, m store.Machine, keys bool) (storeLibrary, error) {
	lister, ok := s.view.(Librarian)
	// A machine outside a space (the local one before an admin claims it) keeps its library to itself.
	if m.SpaceID == "" {
		return storeLibrary{}, fail("not_found", "Библиотеки этой машины нет на хабе")
	}
	if !ok {
		return s.grantedLibrary(ctx, u, m, keys)
	}
	t, err := s.read(ctx, m)
	if err != nil {
		return storeLibrary{}, err
	}
	spaceID := m.SpaceID
	email := normEmail(u.Email)
	rows, err := t.projects()
	if err != nil {
		return storeLibrary{}, err
	}
	// Only the projects open to the person are read from the store: a project closed to them is not there
	// for them, and reading the whole space's library for one person's list is what made a cold hub too slow to answer.
	recorded := make(map[string]project, len(rows))
	roles := make(map[string]folded, len(rows))
	also := make([]string, 0, len(rows))
	for _, p := range rows {
		f, err := t.fold(p, email)
		if err != nil {
			return storeLibrary{}, err
		}
		if f.Role == "" {
			continue
		}
		recorded[p.ID] = p
		roles[p.ID] = f
		also = append(also, p.ID)
	}
	items, err := lister.Library(ctx, spaceID, also)
	if err != nil {
		return storeLibrary{}, err
	}
	demand := s.Policy(ctx, m.SpaceID).Copies == store.DesignCopiesDemand
	taken, err := t.copiesOf(m.ID)
	if err != nil {
		return storeLibrary{}, err
	}
	place := func(a *storeArtifact, p project) {
		if p.local() {
			a.Placement = store.DesignOnMachine
		}
		a.Taken = taken[a.ID]
		a.Away = demand && a.Role != roleOwner && !a.Taken
	}
	out := storeLibrary{Artifacts: []storeArtifact{}, Missing: libraryMissing,
		Layout: storeLayout{Folders: []storeFolder{}, Placed: map[string]string{}, Systems: map[string]any{}}}
	seen := map[string]bool{}
	hubOwns := s.OwnerOn(ctx, m)
	var covers map[string]string
	if c, ok := s.view.(Coverer); ok {
		covers, _ = c.CoverVersions(ctx, spaceID)
	}
	for _, it := range items {
		// Only a project the hub has a row for, as the store's reads through the hub (team.go): an unrecorded one is
		// still the machines', and its access is theirs to tell.
		p, ok := recorded[it.ID]
		if !ok {
			continue
		}
		title := it.Title
		if title == "" {
			title = it.ID
		}
		a := storeArtifact{ID: it.ID, Title: title, UpdatedAt: it.UpdatedAt, Kind: it.Kind, Boards: it.Boards, Convs: []string{}, Role: roles[it.ID].Role, AccessSource: roles[it.ID].Source, AccessUntil: roles[it.ID].Until}
		if a.Boards == nil {
			a.Boards = []LibraryBoard{}
		}
		if p.Owner != "" {
			name := p.OwnerName
			if name == "" {
				name, _, _ = strings.Cut(p.Owner, "@")
			}
			a.Owner = &storeOwner{Name: name, Me: p.Owner == email}
		}
		if hubOwns {
			if mr, err := t.metaOf(it.ID); err == nil {
				a.WorkMachine = mr.WorkMachine
				if mr.Title != "" {
					a.Title = mr.Title
				}
				if mr.Preview != "" {
					p := mr.Preview
					a.Cover = &p
				}
			}
		}
		if sha := covers[it.ID]; sha != "" && a.Cover == nil {
			u := coverURL(it.ID, sha)
			a.Cover = &u
		}
		seen[it.ID] = true
		place(&a, p)
		out.Artifacts = append(out.Artifacts, a)
	}
	// The hub's own rows: a recorded project the person has a role in is in their library whether or not the store has
	// its files and whether or not its machine is on.
	if hubOwns {
		for _, id := range also {
			if seen[id] {
				continue
			}
			p, ok := recorded[id]
			if !ok {
				continue
			}
			mr, err := t.metaOf(id)
			if err != nil {
				continue
			}
			a := storeArtifact{ID: id, Title: mr.Title, UpdatedAt: mr.UpdatedAt, Kind: libraryKind(mr.Kind), Boards: []LibraryBoard{}, Convs: []string{}, Role: roles[id].Role, AccessSource: roles[id].Source, AccessUntil: roles[id].Until, WorkMachine: mr.WorkMachine}
			if a.Title == "" {
				a.Title = id
			}
			if mr.Preview != "" {
				pv := mr.Preview
				a.Cover = &pv
			}
			if p.Owner != "" {
				name := p.OwnerName
				if name == "" {
					name, _, _ = strings.Cut(p.Owner, "@")
				}
				a.Owner = &storeOwner{Name: name, Me: p.Owner == email}
			}
			seen[id] = true
			place(&a, p)
			out.Artifacts = append(out.Artifacts, a)
		}
	}
	s.attachRecordFacts(ctx, spaceID, out.Artifacts)
	// Projects other spaces shared with the person by name (foreign.go), for a page that reads card keys.
	if keys {
		far, err := s.foreignLibrary(ctx, u, m)
		if err != nil {
			return storeLibrary{}, err
		}
		out.Artifacts = append(out.Artifacts, far...)
	}
	sort.SliceStable(out.Artifacts, func(i, j int) bool { return out.Artifacts[i].UpdatedAt > out.Artifacts[j].UpdatedAt })
	// The person's shelves: their own layout file, with the projects they cannot see left out.
	if raw, err := lister.ReadFile(ctx, spaceID, ".folders/"+layoutKey(email)+".json", 1<<20); err == nil && raw != nil {
		var f struct {
			Folders []storeFolder     `json:"folders"`
			Placed  map[string]string `json:"placed"`
		}
		if json.Unmarshal(raw, &f) == nil {
			known := map[string]bool{}
			for _, fo := range f.Folders {
				if folderIDRe.MatchString(fo.ID) && fo.Name != "" {
					known[fo.ID] = true
					out.Layout.Folders = append(out.Layout.Folders, fo)
				}
			}
			for p, fo := range f.Placed {
				if known[fo] && seen[p] {
					out.Layout.Placed[p] = fo
				}
			}
		}
	}
	return out, nil
}

// Without a file store, each machine's projects have independent identities. Only
// explicit project grants and owned projects may be discovered from another machine.
func (s *Service) grantedLibrary(ctx context.Context, u store.User, m store.Machine, keys bool) (storeLibrary, error) {
	out := storeLibrary{MetadataOnly: true, Artifacts: []storeArtifact{}, Missing: libraryMissing,
		Layout: storeLayout{Folders: []storeFolder{}, Placed: map[string]string{}, Systems: map[string]any{}}}
	email := normEmail(u.Email)
	verified, err := s.db.S().UserIDByVerifiedEmail(ctx, email)
	if err != nil {
		return out, err
	}
	if u.DisabledAt != nil || verified == "" || verified != u.ID {
		return out, nil
	}
	t, err := s.read(ctx, m)
	if err != nil {
		return out, err
	}
	// Shortlist rows by person, accepted invitation or team grant. The regular fold
	// below verifies membership, current role, expiry, and revocation on each row.
	// A slug held by two machines is two cards: each is named by its holder (cardkey.go), never by the slug alone.
	// Which machines' rows count: the live ones, and with a shared library a revoked one's too when no live machine of
	// the space holds the project.
	holds := `m.disabled_at IS NULL AND m.revoked_at IS NULL`
	if s.shared {
		holds = `(m.disabled_at IS NULL AND m.revoked_at IS NULL OR m.revoked_at IS NOT NULL AND NOT EXISTS (
			SELECT 1 FROM design_projects lp JOIN machines lm ON lm.id=lp.machine_id
			WHERE lp.project_id=p.project_id AND lm.space_id=m.space_id AND lm.revoked_at IS NULL))`
	}
	rows, err := t.q.Query(ctx, `SELECT p.project_id, p.machine_id FROM design_projects p JOIN machines m ON m.id=p.machine_id
		WHERE m.space_id=? AND `+holds+` AND (
			p.owner_email=? OR EXISTS (SELECT 1 FROM design_members g WHERE g.machine_id=p.machine_id AND g.project_id=p.project_id AND g.person_email=?)
			OR EXISTS (SELECT 1 FROM design_invites i JOIN design_invite_acceptances a ON a.invite_id=i.id WHERE i.machine_id=p.machine_id AND i.project_id=p.project_id AND a.person_email=?)
			OR EXISTS (SELECT 1 FROM design_team_grants g WHERE g.machine_id=p.machine_id AND g.project_id=p.project_id AND (
				g.team_id IN (SELECT team_id FROM team_members WHERE user_id=?) OR
				g.team_id IN (SELECT 'space:' || space_id FROM memberships WHERE user_id=?)))
			OR (p.team_level <> 'none' AND (COALESCE(p.home_team, '') = '' OR
				p.home_team IN (SELECT team_id FROM team_members WHERE user_id=?) OR
				p.home_team IN (SELECT 'space:' || space_id FROM memberships WHERE user_id=?))))
		ORDER BY p.updated_at DESC, p.project_id, p.machine_id`, m.SpaceID, email, email, email, u.ID, u.ID, u.ID, u.ID)
	if err != nil {
		return out, err
	}
	type candidate struct{ id, holder string }
	var candidates []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.id, &c.holder); err != nil {
			rows.Close()
			return out, err
		}
		candidates = append(candidates, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, err
	}
	// The asking machine's own copies come first: a page that does not read card keys keeps one card per slug.
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].holder == m.ID && candidates[j].holder != m.ID })
	listed := map[string]bool{}
	// Resolve grants against the original machine's independent rows. The holder is
	// only a database key and is never returned or admitted as a runtime.
	holders := map[string]*txn{}
	for _, c := range candidates {
		holder := holders[c.holder]
		if holder == nil {
			machine, err := t.st.MachineByID(ctx, c.holder)
			if err != nil {
				return out, err
			}
			if machine.SpaceID != m.SpaceID || machine.RevokedAt == nil && machine.DisabledAt != nil || machine.RevokedAt != nil && !s.shared {
				continue
			}
			row := *t
			row.m, row.shared = machine, false
			holder = &row
			holders[c.holder] = holder
		}
		p, err := holder.getProject(c.id, false)
		if err != nil {
			return out, err
		}
		if p == nil {
			continue
		}
		// A level the project got by default is not a grant to a shared card; one its owner chose in the access dialog
		// is, and fold weighs it like any other.
		if !holder.teamChosen(c.id) {
			p.TeamLevel = levelNone
		}
		f, err := holder.fold(*p, email)
		if err != nil {
			return out, err
		}
		if f.Role == "" {
			continue
		}
		meta, err := holder.metaOf(c.id)
		if err != nil {
			return out, err
		}
		title := meta.Title
		if title == "" {
			title = c.id
		}
		card := storeArtifact{ID: c.id, Title: title, Kind: libraryKind(meta.Kind), UpdatedAt: meta.UpdatedAt,
			Boards: []LibraryBoard{}, Convs: []string{}, Role: f.Role, AccessSource: f.Source, AccessUntil: f.Until}
		if c.holder != m.ID {
			if !keys && listed[c.id] {
				continue
			}
			if keys {
				card.CardKey = cardKey(c.holder, c.id)
			}
		}
		listed[c.id] = true
		if p.Owner != "" {
			name := p.OwnerName
			if name == "" {
				name, _, _ = strings.Cut(p.Owner, "@")
			}
			card.Owner = &storeOwner{Name: name, Me: p.Owner == email}
		}
		out.Artifacts = append(out.Artifacts, card)
	}
	return out, nil
}

// libraryKind is a kind of the library's own vocabulary (wire.DesignKind): a kit or a document type the page does not list
// among projects, and a kind the hub has no word for, are shown as a site.
func libraryKind(k string) string {
	switch k {
	case "slides", "deck":
		return "slides"
	case "ds", "video", "scene3d":
		return k
	}
	return "site"
}

// coverRoute is GET <platform>/design/store-cover?project=<id>: the cover of a project the person may open.
func (s *Service) coverRoute(w http.ResponseWriter, r *http.Request, u store.User, m store.Machine) error {
	c, ok := s.view.(Coverer)
	id := r.URL.Query().Get("project")
	if !ok || m.SpaceID == "" || !projectIDRe.MatchString(id) {
		return fail("not_found", "Обложки нет")
	}
	if may, err := s.mayOpen(r.Context(), u, m, id); err != nil || !may {
		if err != nil {
			return err
		}
		return fail("not_found", "Обложки нет")
	}
	b, err := c.Cover(r.Context(), m.SpaceID, id, maxCover)
	if err != nil {
		return err
	}
	if len(b) == 0 {
		return fail("not_found", "Обложки нет")
	}
	if r.URL.Query().Get("preview") == "small" {
		b = thumbnail.Small(b)
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(b)
	return nil
}

// mayOpen tells whether the person has a role in a project the hub has a row for.
func (s *Service) mayOpen(ctx context.Context, u store.User, m store.Machine, id string) (bool, error) {
	t, err := s.read(ctx, m)
	if err != nil {
		return false, err
	}
	rows, err := t.projects()
	if err != nil {
		return false, err
	}
	for _, p := range rows {
		if p.ID != id {
			continue
		}
		f, err := t.fold(p, normEmail(u.Email))
		if err != nil {
			return false, err
		}
		return f.Role != "", nil
	}
	return false, nil
}

// attachRecordFacts gives each project the outcome of its last check and its format's release from the record its
// machine keeps in the store: a library read with the machine off shows the same badges as with it on.
func (s *Service) attachRecordFacts(ctx context.Context, spaceID string, arts []storeArtifact) {
	if s.records == nil {
		return
	}
	for i := range arts {
		if ctx.Err() != nil {
			return
		}
		rec, ok, err := s.records(ctx, spaceID, arts[i].ID)
		if err != nil || !ok {
			continue
		}
		arts[i].Check, arts[i].Release = rec.Check, rec.Release
	}
}
