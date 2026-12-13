package app

import (
	"context"
	"html"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"student_dormitory/internal/modules/applications"
	"student_dormitory/internal/modules/audit"
	"student_dormitory/internal/platform/requestid"
)

func assertReferenceText(t *testing.T, f *authFixture, cookie *http.Cookie, path string, captions, hiddenIDs []string) {
	t.Helper()
	page := perform(f.app.Handler(), "GET", path, cookie, nil, "")
	if page.Code != 200 {
		t.Fatalf("%s: %d", path, page.Code)
	}
	text := html.UnescapeString(regexp.MustCompile(`<[^>]*>`).ReplaceAllString(page.Body.String(), " "))
	for _, caption := range captions {
		if !strings.Contains(text, caption) {
			t.Errorf("%s: missing caption %q", path, caption)
		}
	}
	for _, id := range hiddenIDs {
		if strings.Contains(text, id) {
			t.Errorf("%s: visible internal ID %q", path, id)
		}
	}
	if strings.Contains(page.Body.String(), "<script>NAME</script>") {
		t.Errorf("%s: name rendered as HTML", path)
	}
}

func TestReferenceCaptionsAcrossAuthorizedPages(t *testing.T) {
	f := newAuthFixture(t)
	student, _ := login(t, f, "student")
	admin, _ := login(t, f, "system_admin")
	chair, _ := login(t, f, "administration")
	reviewer, _ := login(t, f, "registry_staff")
	ctx := requestid.WithID(context.Background(), "reference-captions")
	studentID, reviewerID, chairID := f.credentials["student"].UserID, f.credentials["registry_staff"].UserID, f.credentials["administration"].UserID
	for id, name := range map[string]string{studentID: "Алия Тестова", reviewerID: "Иван Проверяющий <script>NAME</script>", chairID: "Елена Председатель"} {
		if _, err := f.app.db.ExecContext(ctx, `UPDATE auth_users SET display_name=? WHERE id=?`, name, id); err != nil {
			t.Fatal(err)
		}
	}
	studentCaption := "Алия Тестова (Студент)"
	reviewerCaption := "Иван Проверяющий <script>NAME</script> (Сотрудник реестра)"
	chairCaption := "Елена Председатель (Администрация)"
	assertReferenceText(t, f, student, "/account", []string{studentCaption}, []string{studentID})
	assertReferenceText(t, f, admin, "/admin/users", []string{studentCaption, reviewerCaption, chairCaption}, []string{studentID, reviewerID, chairID})
	path := newApplicationHTTP(t, f, student)
	id := strings.TrimPrefix(path, "/applications/")
	assertReferenceText(t, f, student, "/applications", []string{"Черновик заявления (Документы Студента)"}, []string{id})
	apps := applications.NewService(applications.NewRepository(f.app.db), f.service, audit.NewRecorder(f.app.db), f.service)
	a, _, err := apps.Detail(ctx, studentID, id)
	if err != nil {
		t.Fatal(err)
	}
	a, err = apps.Submit(ctx, studentID, id, a.SubmitKey, applications.ConsentVersion, true, a.Version)
	if err != nil {
		t.Fatal(err)
	}
	caption := "Заявление " + a.Number() + " (Документы Студента)"
	assertReferenceText(t, f, chair, "/staff/application-assignments", []string{caption, reviewerCaption}, []string{id, reviewerID})
	reviews := applications.NewReviewService(apps, f.service)
	if err := reviews.Assign(ctx, chairID, id, reviewerID, a.Version); err != nil {
		t.Fatal(err)
	}
	a, _, _ = apps.Detail(ctx, studentID, id)
	if err := reviews.Review(ctx, reviewerID, id, "completed", "Checked", true, a.Version); err != nil {
		t.Fatal(err)
	}
	committee := applications.NewCommitteeService(apps, f.service)
	if err := committee.Configure(ctx, chairID, []string{chairID, reviewerID}, chairID); err != nil {
		t.Fatal(err)
	}
	assertReferenceText(t, f, chair, "/commission/setup", []string{chairCaption, reviewerCaption}, []string{chairID, reviewerID})
	assertReferenceText(t, f, chair, "/commission", []string{caption}, []string{id})
	c, err := committee.Open(ctx, chairID, id, "")
	if err != nil {
		t.Fatal(err)
	}
	assertReferenceText(t, f, chair, "/commission", []string{caption}, []string{id, c.ID})
	for _, path := range []string{c.URL(), c.URL() + "?print=1"} {
		assertReferenceText(t, f, chair, path, []string{caption, chairCaption, reviewerCaption}, []string{id, c.ID, reviewerID, chairID})
	}
	assertReferenceText(t, f, student, path, []string{caption, reviewerCaption}, []string{id, studentID, reviewerID})
	assertReferenceText(t, f, reviewer, "/staff/applications", []string{caption, reviewerCaption}, []string{id, reviewerID})
	assertReferenceText(t, f, chair, "/staff/history", []string{reviewerCaption}, []string{reviewerID})
	assertReferenceText(t, f, student, "/account/notifications", []string{caption}, []string{id})
	assertReferenceText(t, f, chair, c.URL()+"?lang=kk", []string{"Өтініш " + a.Number() + " (Документы Студента)", "Елена Председатель (Әкімшілік)"}, []string{id, chairID})
	for _, cookie := range []*http.Cookie{student, admin} {
		page := perform(f.app.Handler(), "GET", c.URL(), cookie, nil, "")
		if page.Code != 403 || strings.Contains(page.Body.String(), "Документы Студента") || strings.Contains(page.Body.String(), reviewerCaption) {
			t.Fatal("caption bypassed case authorization")
		}
	}
}
