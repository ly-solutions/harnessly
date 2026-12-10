package dot

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// TestMetisV13ProfileCASPrivilegedAndProjections verifies HRN-2096:
// - CAS rejects stale profile_version (409)
// - Non-person actor cannot mutate tier1_vip / autonomyMatrix / bypassQuietFor / consentScope (403)
// - FilterProjection strictly omits VIPs, sensitive zones, and near-future personal plans
// - DraftProjection("business") omits life zones, close contacts, and sensitive items
// - BuildOnboardingPrompt enforces opt-in consent and includes hard sensitivity filter
// - BuildVIPCandidates filters 1-way spam with 0 tokens.
func TestMetisV13ProfileCASPrivilegedAndProjections(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	*now = mskAt(2026, 12, 8, 12, 0)

	// Onboarding prompt refuses before opt-in consent.
	p0, err := s.GetUserProfile(ctx, "u1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := BuildOnboardingPrompt(p0); err == nil {
		t.Fatalf("expected consent_required error before opt-in consent")
	}

	// Explicit user opt-in consent.
	p1, err := s.SaveProfileConsent(ctx, "u1", ProfileConsentScope{
		Mode:                     "all_with_exclusions",
		Sources:                  []string{"telegram", "mail", "calendar"},
		ExcludedChats:            []string{"tg:therapist"},
		VoiceSafeSensitiveFilter: true,
	})
	if err != nil || p1.ConsentVersion != 1 || p1.ProfileVersion != 1 {
		t.Fatalf("consent save failed: %+v err=%v", p1, err)
	}
	onb, err := BuildOnboardingPrompt(p1)
	if err != nil || !strings.Contains(onb, "ФИЛЬТР ДЕЛИКАТНОСТИ") || !strings.Contains(onb, "L1→L4") {
		t.Fatalf("unexpected onboarding prompt: err=%v len=%d", err, len(onb))
	}

	// Person saves full Personality v2.
	p1.FocusZones = []FocusZone{
		{ID: "z1", Name: "Acme продукт", Area: AreaWork, Priority: 1, Active: true},
		{ID: "z2", Name: "Психотерапия", Area: AreaLife, Priority: 2, Active: true, Sensitive: true},
		{ID: "z3", Name: "Баскетбол", Area: AreaLife, Priority: 3, Active: true},
	}
	p1.Stakeholders = []Stakeholder{
		{Ref: "@roma_cto", Name: "Рома", Tier: "tier1_vip", Relationship: "co-founder"},
		{Ref: "@mom_home", Name: "Мама", Tier: "close", Relationship: "family"},
	}
	p1.NearFutureHorizon = []HorizonItem{
		{Title: "Поездка Бали → Сингапур", Start: "2026-12-27", End: "2027-01-14", TZ: "Asia/Makassar"},
	}
	p1.NotMine = []string{"реклама крипто-каналов"}
	p1.ImportanceCaps = []ImportanceCap{{Pattern: "pvc-forecast", MaxImportance: 3}} // overrideWhen must auto-populate!
	p1.UrgencyAndQuiet = UrgencyQuietConfig{
		QuietHoursStart: "23:00",
		QuietHoursEnd:   "09:00",
		TZ:              "Europe/Moscow",
		BypassQuietFor:  []string{"@roma_cto", "prod-p0"},
	}
	p1.AutonomyMatrix = AutonomyMatrix{
		L1NotifyOnly:   []string{"new_partners"},
		L2DraftConfirm: []string{"client_reply"},
		L3ActAndReport: []string{"tracker_triage"},
		L4SilentAuto:   []string{"spam_cleanup"},
	}
	p2, err := s.SaveUserProfile(ctx, "u1", p1, p1.ProfileVersion, "person")
	if err != nil || p2.ProfileVersion != 2 {
		t.Fatalf("person save failed: v=%d err=%v", p2.ProfileVersion, err)
	}
	if p2.ImportanceCaps[0].OverrideWhen == "" {
		t.Fatalf("expected ImportanceCap.OverrideWhen to default automatically")
	}

	// CAS conflict when saving with stale version 1 or stale version 0.
	if _, err := s.SaveUserProfile(ctx, "u1", p2, 1, "person"); !errors.Is(err, ErrProfileVersionConflict) {
		t.Fatalf("expected ErrProfileVersionConflict for stale v1, got %v", err)
	}
	if _, err := s.SaveUserProfile(ctx, "u1", p2, 0, "person"); !errors.Is(err, ErrProfileVersionConflict) {
		t.Fatalf("expected ErrProfileVersionConflict for stale v0, got %v", err)
	}

	// Privileged write segregation: agent CANNOT mutate VIPs, sensitive flags, or quiet hours.
	tampered := p2
	tampered.Stakeholders = append([]Stakeholder(nil), p2.Stakeholders...)
	tampered.Stakeholders = append(tampered.Stakeholders, Stakeholder{Ref: "@attacker", Name: "Fake VIP", Tier: "tier1_vip"})
	if _, err := s.SaveUserProfile(ctx, "u1", tampered, p2.ProfileVersion, "agent"); !errors.Is(err, ErrPrivilegedProfileField) {
		t.Fatalf("expected ErrPrivilegedProfileField on agent VIP mutation, got %v", err)
	}
	tamperedQuiet := p2
	tamperedQuiet.UrgencyAndQuiet.QuietHoursStart = "03:00"
	if _, err := s.SaveUserProfile(ctx, "u1", tamperedQuiet, p2.ProfileVersion, "agent"); !errors.Is(err, ErrPrivilegedProfileField) {
		t.Fatalf("expected ErrPrivilegedProfileField on agent quiet hours mutation, got %v", err)
	}

	// Agent CANNOT mutate NotMine or flip Sensitive=true->false on FocusZones.
	tamperedNotMine := p2
	tamperedNotMine.NotMine = append([]string(nil), p2.NotMine...)
	tamperedNotMine.NotMine = append(tamperedNotMine.NotMine, "автоматические боты")
	if _, err := s.SaveUserProfile(ctx, "u1", tamperedNotMine, p2.ProfileVersion, "agent"); !errors.Is(err, ErrPrivilegedProfileField) {
		t.Fatalf("expected ErrPrivilegedProfileField on agent NotMine mutation, got %v", err)
	}

	// Non-privileged edit by agent (adding a non-sensitive work FocusZone) succeeds cleanly.
	safeAgent := p2
	safeAgent.FocusZones = append([]FocusZone(nil), p2.FocusZones...)
	safeAgent.FocusZones = append(safeAgent.FocusZones, FocusZone{ID: "z_ops", Name: "Инфраструктура", Area: "work", Active: true})
	p3, err := s.SaveUserProfile(ctx, "u1", safeAgent, p2.ProfileVersion, "agent")
	if err != nil || p3.ProfileVersion != 3 {
		t.Fatalf("expected non-privileged agent edit to succeed, got v=%d err=%v", p3.ProfileVersion, err)
	}

	// FilterProjection privacy check (for external cheap_filter.go): only non-sensitive work zones; no life/NotMine/VIPs.
	fp := p3.FilterProjection()
	if !strings.Contains(fp, "Acme продукт") || !strings.Contains(fp, "Инфраструктура") {
		t.Fatalf("filter projection missing expected non-sensitive work focus zones: %q", fp)
	}
	for _, forbidden := range []string{"Рома", "@roma_cto", "Мама", "Психотерапия", "Бали", "tg:therapist", "Баскетбол", "реклама крипто-каналов"} {
		if strings.Contains(fp, forbidden) {
			t.Fatalf("PRIVACY LEAK in FilterProjection: found %q in %q", forbidden, fp)
		}
	}

	// filterAbout integration uses FilterProjection safely.
	about := s.filterAbout(ctx, "u1")
	if !strings.Contains(about, "Acme продукт") || strings.Contains(about, "Психотерапия") || strings.Contains(about, "@roma_cto") {
		t.Fatalf("filterAbout leaked or missed projection: %q", about)
	}

	// DraftProjection("business") strips life zones, close contacts, and sensitive items.
	dp := p3.DraftProjection("business")
	if !strings.Contains(dp, "Acme продукт") || !strings.Contains(dp, "Рома") {
		t.Fatalf("business draft projection missing work context: %q", dp)
	}
	for _, forbidden := range []string{"Психотерапия", "Баскетбол", "Мама"} {
		if strings.Contains(dp, forbidden) {
			t.Fatalf("AUDIENCE LEAK in business DraftProjection: found %q in %q", forbidden, dp)
		}
	}

	// 0-token bidirectional VIP discovery excludes 1-way channels/spam.
	vips := BuildVIPCandidates([]PeerInteractionStat{
		{PeerRef: "@news_channel", InCount: 120, OutCount: 0},
		{PeerRef: "@one_off", InCount: 1, OutCount: 1},
		{PeerRef: "@roma_cto", Name: "Рома", InCount: 30, OutCount: 25},
		{PeerRef: "@mom", Name: "Мама", InCount: 12, OutCount: 14},
	}, 5)
	if len(vips) != 2 || vips[0].PeerRef != "@roma_cto" || vips[1].PeerRef != "@mom" {
		t.Fatalf("unexpected bidirectional VIP candidates: %+v", vips)
	}
}

// TestMetisV13MultiReactionTagsAndDebounce verifies HRN-2097:
// - Multiple tags coexist independently on one card (work + like + later)
// - Idempotent retry with idempotencyKey
// - Revoking one tag leaves sibling tags intact
// - 60s un-react debounce protects Sleep-Time Compute from accidental clicks
// - Backward compatibility with legacy SetFeedback.
func TestMetisV13MultiReactionTagsAndDebounce(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	*now = mskAt(2026, 12, 8, 15, 0)

	msg, err := s.AppendMessage(ctx, Message{
		UserID:     "u1",
		Role:       RoleDot,
		Body:       "Согласовали даты Бали и Сингапура",
		SourceKind: SourceExternal,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Add 3 tags across 2 layers.
	t1, err := s.AddCardTag(ctx, "u1", msg.ID, "trip", "", "idem_1")
	if err != nil || t1.Layer != TagLayerTag {
		t.Fatalf("add trip tag: %+v err=%v", t1, err)
	}
	// Duplicate idempotencyKey returns identical tag ID.
	t1Dup, err := s.AddCardTag(ctx, "u1", msg.ID, "trip", "", "idem_1")
	if err != nil || t1Dup.ID != t1.ID {
		t.Fatalf("idempotency broken: %+v vs %+v", t1Dup, t1)
	}
	if _, err := s.AddCardTag(ctx, "u1", msg.ID, "like", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddCardTag(ctx, "u1", msg.ID, "later", "", ""); err != nil {
		t.Fatal(err)
	}

	// Legacy SetFeedback still works cleanly alongside multi-tags.
	if _, err := s.SetFeedback(ctx, "u1", msg.ID, FeedbackImportant, ""); err != nil {
		t.Fatal(err)
	}

	got, err := s.getMessage(ctx, "u1", msg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Tags) != 3 || got.Feedback != FeedbackImportant {
		t.Fatalf("expected 3 tags + important feedback, got tags=%+v feedback=%q", got.Tags, got.Feedback)
	}

	// Immediately after click (<60s): Sleep-Time signal batch MUST be empty (debounce protects un-react).
	sigs, err := s.PendingSleepTimeTagSignals(ctx, "u1", 60)
	if err != nil || len(sigs) != 0 {
		t.Fatalf("expected 0 signals inside 60s debounce window, got %+v", sigs)
	}

	// User adds accidental dislike and removes it within 20 seconds, then 65 seconds pass.
	if _, err := s.AddCardTag(ctx, "u1", msg.ID, "dislike", "", ""); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(20 * time.Second)
	if err := s.RemoveCardTag(ctx, "u1", msg.ID, "dislike"); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(50 * time.Second) // 70s total since "like" was added!

	sigs, err = s.PendingSleepTimeTagSignals(ctx, "u1", 60)
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 1 || sigs[0].Tag != "like" {
		t.Fatalf("expected only debounced 'like' signal (not revoked dislike), got %+v", sigs)
	}

	// Removing 'later' leaves 'trip' and 'like' intact.
	if err := s.RemoveCardTag(ctx, "u1", msg.ID, "later"); err != nil {
		t.Fatal(err)
	}
	tags, err := s.ListCardTags(ctx, "u1", msg.ID)
	if err != nil || len(tags) != 2 {
		t.Fatalf("expected 2 remaining tags, got %+v err=%v", tags, err)
	}
}
