package applications

import (
	"bytes"
	"errors"
	"student_dormitory/internal/modules/auth"
	"testing"
	"time"
)

func committeeFixture(t *testing.T) (*reviewFixture, *CommitteeService, Application) {
	t.Helper()
	w := workflow(t)
	directory := auth.NewService(auth.NewRepository(w.db), w.s.audit, auth.Options{})
	c := NewCommitteeService(w.s, directory)
	if err := c.Configure(w.ctx, "coordinator", []string{"coordinator", "reviewer", "reviewer2"}, "coordinator"); err != nil {
		t.Fatal(err)
	}
	a := ready(t, w.s, w.ctx)
	a = w.assigned(t, a)
	if err := w.review.Review(w.ctx, "reviewer", a.ID, "completed", "checked", true, a.Version); err != nil {
		t.Fatal(err)
	}
	return w, c, w.current(t, a.ID)
}
func TestCommitteeSnapshotVoteChangesAndCalculatedRejection(t *testing.T) {
	w, c, a := committeeFixture(t)
	opened, err := c.Open(w.ctx, "coordinator", a.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Configure(w.ctx, "coordinator", []string{"coordinator", "reviewer"}, "coordinator"); err != nil {
		t.Fatal(err)
	}
	workspace, err := c.Workspace(w.ctx, "reviewer2", opened.ID)
	if err != nil || len(workspace.Members) != 3 {
		t.Fatal("composition was not frozen", err)
	}
	if err := c.Vote(w.ctx, "coordinator", opened.ID, "yes", 1); err != nil {
		t.Fatal(err)
	}
	if err := c.Vote(w.ctx, "coordinator", opened.ID, "no", 2); err != nil {
		t.Fatal(err)
	}
	if err := c.Vote(w.ctx, "reviewer", opened.ID, "abstain", 3); err != nil {
		t.Fatal(err)
	}
	if err := c.Finalize(w.ctx, "reviewer", opened.ID, "reason", 4); !errors.Is(err, auth.ErrForbidden) {
		t.Fatal("non chair closed", err)
	}
	if err := c.Finalize(w.ctx, "coordinator", opened.ID, "", 4); !errors.Is(err, ErrValidation) {
		t.Fatal("rejection without basis", err)
	}
	if err := c.Finalize(w.ctx, "coordinator", opened.ID, "Rejected by votes", 4); err != nil {
		t.Fatal(err)
	}
	workspace, err = c.Workspace(w.ctx, "reviewer", opened.ID)
	if err != nil || workspace.Case.State != "rejected" || workspace.Case.EffectiveAt != "" || len(workspace.Votes) != 2 || len(workspace.History) != 5 {
		t.Fatal("wrong rejection/history", workspace.Case, err)
	}
	if err := c.Vote(w.ctx, "reviewer", opened.ID, "yes", 5); !errors.Is(err, ErrConflict) {
		t.Fatal("vote after closure", err)
	}
	newApp, err := w.s.Create(w.ctx, "one")
	if err != nil || newApp.ID == a.ID {
		t.Fatal("completed process blocks new application", err)
	}
}
func TestQueueOrderTieBreakExplanationAndPreservedInitialDate(t *testing.T) {
	w, c, a := committeeFixture(t)
	b, err := w.s.Create(w.ctx, "two")
	if err != nil {
		t.Fatal(err)
	}
	if err := w.s.Edit(w.ctx, "two", b.ID, valid(), b.Version); err != nil {
		t.Fatal(err)
	}
	b, _, _ = w.s.Detail(w.ctx, "two", b.ID)
	b, err = w.s.Submit(w.ctx, "two", b.ID, b.SubmitKey, ConsentVersion, true, b.Version)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.review.Assign(w.ctx, "coordinator", b.ID, "reviewer", b.Version); err != nil {
		t.Fatal(err)
	}
	b, _, _ = w.s.Detail(w.ctx, "two", b.ID)
	// Same timestamp: registration number is the deterministic second criterion.
	if _, err := w.db.ExecContext(w.ctx, `UPDATE applications SET submitted_at=? WHERE id=?`, a.SubmittedAt, b.ID); err != nil {
		t.Fatal(err)
	}
	if err := w.review.Review(w.ctx, "reviewer", b.ID, "completed", "checked", true, b.Version); err != nil {
		t.Fatal(err)
	}
	queue, err := c.Queue(w.ctx, "coordinator")
	q := queue.Entries
	if err != nil || len(q) != 2 || q[0].ApplicationID != a.ID || q[1].Algorithm != "fifo-v1" || q[1].Position != 2 || q[1].Explanation == "" {
		t.Fatal("ranking", q, err)
	}
	if _, err := c.Open(w.ctx, "coordinator", b.ID, ""); !errors.Is(err, ErrValidation) {
		t.Fatal("out of order without explanation", err)
	}
	if _, err := c.Open(w.ctx, "coordinator", b.ID, "Urgent consideration justified"); err != nil {
		t.Fatal(err)
	}
	// Corrections retain the original submission timestamp and registration.
	if err := w.review.Review(w.ctx, "reviewer", a.ID, "needs_information", "Correct request", false, a.Version); err != nil {
		t.Fatal(err)
	}
	a = w.current(t, a.ID)
	if err := w.s.Edit(w.ctx, "one", a.ID, valid(), a.Version); err != nil {
		t.Fatal(err)
	}
	resubmitted := w.submitted(t, w.current(t, a.ID))
	if resubmitted.SubmittedAt != a.SubmittedAt || resubmitted.Registration != a.Registration {
		t.Fatal("resubmission reordered")
	}
}
func TestCommissionDocumentScopeRevocationAndAtomicDecision(t *testing.T) {
	w := workflow(t)
	directory := auth.NewService(auth.NewRepository(w.db), w.s.audit, auth.Options{})
	c := NewCommitteeService(w.s, directory)
	if err := c.Configure(w.ctx, "coordinator", []string{"coordinator", "reviewer"}, "coordinator"); err != nil {
		t.Fatal(err)
	}
	a := ready(t, w.s, w.ctx)
	d := w.upload(t, a, "")
	a = w.assigned(t, w.current(t, a.ID))
	if err := w.review.Review(w.ctx, "reviewer", a.ID, "completed", "checked", true, a.Version); err != nil {
		t.Fatal(err)
	}
	a = w.current(t, a.ID)
	opened, err := c.Open(w.ctx, "coordinator", a.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, user := range []string{"one", "two", "admin", "reviewer2"} {
		if _, r, err := w.docs.OpenCommission(w.ctx, user, opened.ID, d.ID); err == nil {
			r.Close()
			t.Fatal("foreign committee document", user)
		}
	}
	_, r, err := w.docs.OpenCommission(w.ctx, "coordinator", opened.ID, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	r.Close()
	if err := c.Vote(w.ctx, "coordinator", opened.ID, "yes", 1); err != nil {
		t.Fatal(err)
	}
	if err := c.Vote(w.ctx, "reviewer", opened.ID, "yes", 2); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"commission_history", "application_history", "placement_notifications", "audit_events"} {
		if _, err := w.db.ExecContext(w.ctx, `CREATE TRIGGER fail_decision BEFORE INSERT ON `+table+` BEGIN SELECT RAISE(ABORT,'failure'); END`); err != nil {
			t.Fatal(err)
		}
		if err := c.Finalize(w.ctx, "coordinator", opened.ID, "basis", 3); err == nil {
			t.Fatal("decision without", table)
		}
		current, err := c.Workspace(w.ctx, "coordinator", opened.ID)
		if err != nil || current.Case.State != "draft" {
			t.Fatal("partial decision", err)
		}
		w.db.ExecContext(w.ctx, `DROP TRIGGER fail_decision`)
	}
	if err := c.Finalize(w.ctx, "coordinator", opened.ID, "basis", 3); err != nil {
		t.Fatal(err)
	}
	// Read and replay the new notification through the existing cabinet contract.
	ns, err := w.s.Notifications(w.ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	var n Notification
	for _, v := range ns {
		if v.Kind == "decision_approved" {
			n = v
		}
	}
	if n.ID >= 0 {
		t.Fatal("missing decision notification")
	}
	if err := w.s.ReadNotification(w.ctx, "two", n.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("foreign notification", err)
	}
	for i := 0; i < 2; i++ {
		if err := w.s.ReadNotification(w.ctx, "one", n.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.db.ExecContext(w.ctx, `DELETE FROM auth_user_roles WHERE user_id='coordinator'`); err != nil {
		t.Fatal(err)
	}
	if _, reader, err := w.docs.OpenCommission(w.ctx, "coordinator", opened.ID, d.ID); err == nil {
		reader.Close()
		t.Fatal("revoked permission retained")
	}
	if _, err := w.docs.Upload(w.ctx, "one", a.ID, d.DocumentID, "", "file.pdf", a.Version, bytes.NewReader(testPDF())); !errors.Is(err, ErrConflict) {
		t.Fatal("verified upload without correction", err)
	}
}
func TestAcademicYearAlmatyBoundary(t *testing.T) {
	for value, want := range map[string]int{"2026-08-31T18:59:59Z": 2025, "2026-08-31T19:00:00Z": 2026, "2027-08-31T18:59:59Z": 2026} {
		at, err := time.Parse(time.RFC3339, value)
		if err != nil || AcademicYear(at) != want {
			t.Fatal(value, want, AcademicYear(at))
		}
	}
}

func TestQueuePreservesSubmillisecondSubmissionOrder(t *testing.T) {
	w, _, a := committeeFixture(t)
	// RFC3339Nano is not lexically sortable around whole seconds; SQLite's
	// julianday also loses the precision needed for the primary FIFO criterion.
	if _, err := w.db.ExecContext(w.ctx, `INSERT INTO applications(id,user_id,status,fields_json,version,submit_key,submitted_version,submitted_at,consent_version,consent_accepted_at,created_at,content_revision,academic_year) SELECT 'later-number','two',status,fields_json,version,'another-key',submitted_version,submitted_at,consent_version,consent_accepted_at,created_at,content_revision,academic_year FROM applications WHERE id=?`, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := w.s.repo.Register(w.ctx, "later-number"); err != nil {
		t.Fatal(err)
	}
	for _, times := range [][2]string{{"2026-11-17T00:00:00.000000900Z", "2026-11-17T00:00:00.000000100Z"}, {"2026-11-17T00:00:00.1Z", "2026-11-17T00:00:00Z"}} {
		if _, err := w.db.ExecContext(w.ctx, `UPDATE applications SET submitted_at=CASE WHEN id=? THEN ? ELSE ? END WHERE id IN (?, 'later-number')`, a.ID, times[0], times[1], a.ID); err != nil {
			t.Fatal(err)
		}
		list, err := w.s.repo.Verified(w.ctx, a.AcademicYear)
		if err != nil || len(list) != 2 || list[0].ID != "later-number" {
			t.Fatal("FIFO lost timestamp precision", list, err)
		}
	}
}

func TestCommitteeSetupShowsCurrentMemberNames(t *testing.T) {
	w, c, _ := committeeFixture(t)
	members, candidates, err := c.Setup(w.ctx, "coordinator")
	if err != nil {
		t.Fatal(err)
	}
	if len(members) != 3 || len(candidates) != 3 {
		t.Fatal("missing members or candidates")
	}
	for _, m := range members {
		if m.Name != m.ID {
			t.Fatal("current member name missing", m.ID)
		}
		if m.Chair != (m.ID == "coordinator") {
			t.Fatal("wrong chairman")
		}
	}
	// A removed permission must not make the still configured member disappear.
	if _, err := w.db.ExecContext(w.ctx, `UPDATE auth_users SET display_name='Иван Проверяющий' WHERE id='reviewer2'`); err != nil {
		t.Fatal(err)
	}
	if _, err := w.db.ExecContext(w.ctx, `DELETE FROM auth_user_roles WHERE user_id='reviewer2'`); err != nil {
		t.Fatal(err)
	}
	members, candidates, err = c.Setup(w.ctx, "coordinator")
	if err != nil || len(members) != 3 || len(candidates) != 2 {
		t.Fatal("current roster silently changed", err)
	}
	found := false
	for _, m := range members {
		if m.ID == "reviewer2" {
			found = m.Name == "Иван Проверяющий"
		}
	}
	if !found {
		t.Fatal("configured user name lost after permission revocation")
	}
}
func TestNewCommitteeCannotSeeOrReopenPreviousRosterCase(t *testing.T) {
	w, c, a := committeeFixture(t)
	oldCase, err := c.Open(w.ctx, "coordinator", a.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`INSERT INTO auth_users(id,display_name) VALUES ('new-chair','Новый председатель'),('new-member','Новый участник')`, `INSERT INTO auth_user_roles VALUES ('new-chair','administration'),('new-member','commandant')`} {
		if _, err := w.db.ExecContext(w.ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.Configure(w.ctx, "coordinator", []string{"new-chair", "new-member"}, "new-chair"); err != nil {
		t.Fatal(err)
	}
	for _, actor := range []string{"new-chair", "new-member"} {
		overview, err := c.Queue(w.ctx, actor)
		if err != nil || len(overview.Entries) != 0 || len(overview.Cases) != 0 {
			t.Fatal("previous roster case leaked", actor, err)
		}
		if overview.CanOpen != (actor == "new-chair") {
			t.Fatal("wrong open permission")
		}
		if _, err := c.Workspace(w.ctx, actor, oldCase.ID); !errors.Is(err, auth.ErrForbidden) {
			t.Fatal("old case access", err)
		}
	}
	replay, err := c.Open(w.ctx, "new-chair", a.ID, "")
	if !errors.Is(err, auth.ErrForbidden) || replay.ID != "" {
		t.Fatal("old case leaked through open replay", err)
	}
	// A new, unopened application remains available, with its global FIFO rank.
	b, err := w.s.Create(w.ctx, "two")
	if err != nil {
		t.Fatal(err)
	}
	if err := w.s.Edit(w.ctx, "two", b.ID, valid(), b.Version); err != nil {
		t.Fatal(err)
	}
	b, _, _ = w.s.Detail(w.ctx, "two", b.ID)
	b, err = w.s.Submit(w.ctx, "two", b.ID, b.SubmitKey, ConsentVersion, true, b.Version)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.review.Assign(w.ctx, "coordinator", b.ID, "reviewer", b.Version); err != nil {
		t.Fatal(err)
	}
	b, _, _ = w.s.Detail(w.ctx, "two", b.ID)
	if err := w.review.Review(w.ctx, "reviewer", b.ID, "completed", "checked", true, b.Version); err != nil {
		t.Fatal(err)
	}
	overview, err := c.Queue(w.ctx, "new-chair")
	if err != nil || len(overview.Entries) != 1 || overview.Entries[0].ApplicationID != b.ID || overview.Entries[0].Position != 2 {
		t.Fatal("unopened queue or original rank lost", overview, err)
	}
	newCase, err := c.Open(w.ctx, "new-chair", b.ID, "Обоснованное внеочередное рассмотрение")
	if err != nil {
		t.Fatal(err)
	}
	for _, actor := range []string{"new-chair", "new-member"} {
		overview, err := c.Queue(w.ctx, actor)
		if err != nil || len(overview.Entries) != 0 || len(overview.Cases) != 1 || overview.Cases[0].ID != newCase.ID {
			t.Fatal("case visibility mismatch", err)
		}
		if _, err := c.Workspace(w.ctx, actor, newCase.ID); err != nil {
			t.Fatal("listed case cannot be opened", err)
		}
	}
	oldWorkspace, err := c.Workspace(w.ctx, "coordinator", oldCase.ID)
	if err != nil || len(oldWorkspace.Members) != 3 {
		t.Fatal("old snapshot changed", err)
	}
}
