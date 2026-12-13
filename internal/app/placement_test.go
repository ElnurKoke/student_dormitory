package app

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"student_dormitory/internal/modules/applications"
	"student_dormitory/internal/modules/audit"
	"student_dormitory/internal/platform/requestid"
	"testing"
)

func postPlacement(t *testing.T, f *authFixture, cookie *http.Cookie, page, path string, values url.Values) *http.Response {
	t.Helper()
	view := perform(f.app.Handler(), "GET", page, cookie, nil, "")
	if view.Code != 200 {
		t.Fatalf("page %s: %d %s", page, view.Code, view.Body.String())
	}
	values.Set("csrf_token", csrf(t, view))
	w := perform(f.app.Handler(), "POST", path, cookie, values, "")
	if w.Code != 303 {
		t.Fatalf("post %s: %d %s", path, w.Code, w.Body.String())
	}
	return w.Result()
}
func TestPlacementHTTPCompleteWorkflowAndSecurity(t *testing.T) {
	f := newAuthFixture(t)
	student, _ := login(t, f, "student")
	reviewer, _ := login(t, f, "registry_staff")
	chair, _ := login(t, f, "administration")
	commandant, _ := login(t, f, "commandant")
	admin, _ := login(t, f, "system_admin")
	other := secondStudent(t, f, student)
	// Build a published room and two places through the existing inventory forms.
	root := "/staff/dormitories/dev-dorm-1"
	dormPage := perform(f.app.Handler(), "GET", root+"/edit", reviewer, nil, "")
	postPlacement(t, f, reviewer, root+"/edit", root+"/edit", url.Values{"version": {version(t, dormPage.Body.String())}, "name": {"Тестовое общежитие"}, "address": {"Address"}, "operator": {"University"}, "use_basis": {"basis"}, "contacts": {"contact"}, "published": {"on"}})
	building := createInventoryObject(t, f, reviewer, root+"/buildings/new", url.Values{"name": {"A"}})
	floor := createInventoryObject(t, f, reviewer, building+"/floors/new", url.Values{"number": {"1"}})
	room := createInventoryObject(t, f, reviewer, floor+"/rooms/new", inventoryRoomFields())
	bed := createInventoryObject(t, f, reviewer, room+"/beds/new", url.Values{"number": {"1"}, "basis": {"New place"}})
	createInventoryObject(t, f, reviewer, room+"/beds/new", url.Values{"number": {"2"}, "basis": {"Second place in the same room"}})
	parts := strings.Split(bed, "/")
	bedID := parts[len(parts)-1]
	parts = strings.Split(room, "/")
	roomID := parts[len(parts)-1]
	appPath := newApplicationHTTP(t, f, student)
	appID := strings.TrimPrefix(appPath, "/applications/")
	page := perform(f.app.Handler(), "GET", appPath, student, nil, "")
	if w := documentRequest(t, f, student, appPath+"/documents", url.Values{"csrf_token": {csrf(t, page)}, "version": {applicationHidden(t, page.Body.String(), "version")}, "label": {"Proof"}}, "doc.pdf", documentPDF(), ""); w.Code != 303 {
		t.Fatal(w.Code)
	}
	page = perform(f.app.Handler(), "GET", appPath, student, nil, "")
	if w := perform(f.app.Handler(), "POST", appPath+"/submit", student, appSubmission(t, page), ""); w.Code != 303 {
		t.Fatal(w.Code)
	}
	data := workflowWorkspace(t, f, student, appPath)
	postPlacement(t, f, chair, "/staff/application-assignments", "/staff/application-assignments/"+appID, url.Values{"version": {strconv.FormatInt(data.Application.Version, 10)}, "reviewer_id": {f.credentials["registry_staff"].UserID}})
	data = workflowWorkspace(t, f, student, appPath)
	postPlacement(t, f, reviewer, "/staff"+appPath, "/staff"+appPath+"/review", url.Values{"version": {strconv.FormatInt(data.Application.Version, 10)}, "result": {"completed"}, "comment": {"Verified manually"}, "confirm_review": {"on"}})
	selectPath := "/bookings/select?application_id=" + appID
	if w := perform(f.app.Handler(), "GET", selectPath, student, nil, ""); w.Code != 403 {
		t.Fatal("verification gave right", w.Code)
	}
	config := url.Values{"members": {f.credentials["administration"].UserID, f.credentials["registry_staff"].UserID, f.credentials["commandant"].UserID}, "chair": {f.credentials["administration"].UserID}}
	postPlacement(t, f, chair, "/commission/setup", "/commission/setup", config)
	response := postPlacement(t, f, chair, "/commission", "/commission/applications/"+appID+"/open", url.Values{})
	casePath := response.Header.Get("Location")
	if !strings.HasPrefix(casePath, "/commission/cases/") {
		t.Fatal(casePath)
	}
	if w := perform(f.app.Handler(), "GET", selectPath, student, nil, ""); w.Code != 403 {
		t.Fatal("draft gave right", w.Code)
	}
	for _, cookie := range []*http.Cookie{student, other, admin} {
		if w := perform(f.app.Handler(), "GET", casePath, cookie, nil, ""); w.Code != 403 {
			t.Fatal("commission access", w.Code)
		}
	}
	docPath := casePath + "/documents/" + data.Documents[0].ID
	if w := perform(f.app.Handler(), "GET", docPath, chair, nil, ""); w.Code != 200 || !strings.Contains(w.Header().Get("Content-Disposition"), "attachment") {
		t.Fatal("commission document", w.Code)
	}
	if w := perform(f.app.Handler(), "GET", docPath, student, nil, ""); w.Code != 403 {
		t.Fatal("foreign commission file", w.Code)
	}
	for _, cookie := range []*http.Cookie{chair, reviewer} {
		page = perform(f.app.Handler(), "GET", casePath, cookie, nil, "")
		postPlacement(t, f, cookie, casePath, casePath+"/vote", url.Values{"version": {applicationHidden(t, page.Body.String(), "version")}, "vote": {"yes"}})
	}
	for _, path := range []string{casePath, casePath + "?print=1"} {
		assertReferenceText(t, f, chair, path, []string{"Скачать документ: Proof", "administration (Администрация)", "registry_staff (Сотрудник реестра)"}, []string{appID, data.Documents[0].DocumentID, data.Documents[0].ID, f.credentials["administration"].UserID, f.credentials["registry_staff"].UserID})
	}
	page = perform(f.app.Handler(), "GET", casePath, chair, nil, "")
	// Forged outcome is ignored: only persisted votes determine the final result.
	postPlacement(t, f, chair, casePath, casePath+"/finalize", url.Values{"version": {applicationHidden(t, page.Body.String(), "version")}, "basis": {"Approved by recorded votes <script>unsafe</script>"}, "result": {"rejected"}})
	page = perform(f.app.Handler(), "GET", appPath, student, nil, "")
	if page.Code != 200 || !strings.Contains(page.Body.String(), "Одобрено") || strings.Contains(page.Body.String(), "<script>unsafe</script>") {
		t.Fatal("student result", page.Code)
	}
	protocol := perform(f.app.Handler(), "GET", casePath+"?print=1", chair, nil, "")
	if protocol.Code != 200 || !strings.Contains(protocol.Body.String(), "Электронная подпись отсутствует. Протокол не подписан ЭЦП.") || strings.Contains(protocol.Body.String(), `name="vote"`) {
		t.Fatal("protocol signature marker or print layout", protocol.Code)
	}
	for _, path := range []string{casePath, casePath + "?print=1", selectPath + "&room_id=" + roomID} {
		cookie := chair
		if strings.HasPrefix(path, "/bookings") {
			cookie = student
		}
		page = perform(f.app.Handler(), "GET", path+map[bool]string{true: "&lang=kk", false: "?lang=kk"}[strings.Contains(path, "?")], cookie, nil, "")
		if page.Code != 200 || page.Header().Get("Content-Language") != "kk" {
			t.Fatal("KK page", path, page.Code)
		}
	}
	page = perform(f.app.Handler(), "GET", selectPath+"&room_id="+roomID, student, nil, "")
	if !strings.Contains(page.Body.String(), "Комната 101 / Место 1") || !strings.Contains(page.Body.String(), "Комната 101 / Место 2") {
		t.Fatal("room and place numbers are not displayed independently")
	}
	values := url.Values{"csrf_token": {csrf(t, page)}, "application_id": {appID}, "room_id": {roomID}, "bed_id": {bedID}, "operation_key": {applicationHidden(t, page.Body.String(), "operation_key")}}
	if w := perform(f.app.Handler(), "POST", "/bookings/new", student, nil, ""); w.Code != 403 {
		t.Fatal("CSRF bypass", w.Code)
	}
	for i := 0; i < 2; i++ {
		w := perform(f.app.Handler(), "POST", "/bookings/new", student, values, "")
		if w.Code != 303 {
			t.Fatal("book/replay", w.Code, w.Body.String())
		}
		response = w.Result()
	}
	bookingPath := response.Header.Get("Location")
	bookingCaption := "Заявление " + data.Application.Number() + " (Документы Студента)"
	placeCaption := "Тестовое общежитие / A / Комната 101 / Место 1"
	for _, path := range []string{bookingPath, "/bookings"} {
		assertReferenceText(t, f, student, path, []string{bookingCaption, placeCaption}, []string{appID, bedID, roomID})
	}
	for _, path := range []string{"/staff" + bookingPath, "/staff/bookings"} {
		assertReferenceText(t, f, commandant, path, []string{bookingCaption, placeCaption}, []string{appID, bedID, roomID})
	}
	if w := perform(f.app.Handler(), "GET", bookingPath, other, nil, ""); w.Code != 404 {
		t.Fatal("foreign booking", w.Code)
	}
	if w := perform(f.app.Handler(), "GET", "/staff"+bookingPath, admin, nil, ""); w.Code != 403 {
		t.Fatal("admin bypass", w.Code)
	}
	// A new operation on the same place returns current availability with 409.
	values.Set("operation_key", strings.Repeat("a", 48))
	conflict := perform(f.app.Handler(), "POST", "/bookings/new", student, values, "")
	if conflict.Code != 409 || !strings.Contains(conflict.Body.String(), "Забронировано") {
		t.Fatal("conflict does not show availability", conflict.Code)
	}
	staffBooking := "/staff" + bookingPath
	page = perform(f.app.Handler(), "GET", staffBooking, commandant, nil, "")
	if page.Code != 200 {
		t.Fatal(page.Code)
	}
	if w := perform(f.app.Handler(), "POST", staffBooking+"/confirm", commandant, url.Values{"version": {"1"}}, ""); w.Code != 403 {
		t.Fatal("CSRF bypass")
	}
	postPlacement(t, f, commandant, staffBooking, staffBooking+"/confirm", url.Values{"version": {applicationHidden(t, page.Body.String(), "version")}, "operation_key": {applicationHidden(t, page.Body.String(), "operation_key")}, "basis": {"Start contract preparation"}})
	page = perform(f.app.Handler(), "GET", bookingPath+"?lang=kk", student, nil, "")
	if page.Code != 200 || !strings.Contains(page.Body.String(), "Бронь расталды") {
		t.Fatal("confirmed KK detail", page.Code)
	}
	for _, path := range []string{"/bookings", "/staff/bookings", "/commission/setup", "/commission"} {
		cookie := student
		if path == "/staff/bookings" {
			cookie = commandant
		} else if strings.HasPrefix(path, "/commission") {
			cookie = chair
		}
		if w := perform(f.app.Handler(), "GET", path+"?lang=kk", cookie, nil, ""); w.Code != 200 {
			t.Fatal(path, w.Code)
		}
	}
	var notices int
	if err := f.app.db.QueryRowContext(context.Background(), `SELECT count(*) FROM placement_notifications WHERE user_id=?`, f.credentials["student"].UserID).Scan(&notices); err != nil || notices != 3 {
		t.Fatal("notifications", notices, err)
	}
	for _, secret := range []string{"Approved by recorded votes", values.Get("operation_key"), "student@example.test"} {
		if strings.Contains(f.logs.String(), secret) {
			t.Fatal(fmt.Sprintf("sensitive log: %s", secret))
		}
	}
}

func TestCommitteeSetupAndQueueAfterRosterChangeHTTP(t *testing.T) {
	f := newAuthFixture(t)
	student, _ := login(t, f, "student")
	other := secondStudent(t, f, student)
	chair, _ := login(t, f, "administration")
	reviewer, _ := login(t, f, "registry_staff")
	newChair := fixtureReviewer(t, f, reviewer)
	ctx := requestid.WithID(context.Background(), "committee-roster-http")
	apps := applications.NewService(applications.NewRepository(f.app.db), f.service, audit.NewRecorder(f.app.db), f.service)
	reviews := applications.NewReviewService(apps, f.service)
	checked := func(cookie *http.Cookie) applications.Application {
		path := newApplicationHTTP(t, f, cookie)
		session, err := f.service.Session(ctx, cookie.Value)
		if err != nil {
			t.Fatal(err)
		}
		a, _, err := apps.Detail(ctx, session.UserID, strings.TrimPrefix(path, "/applications/"))
		if err != nil {
			t.Fatal(err)
		}
		a, err = apps.Submit(ctx, session.UserID, a.ID, a.SubmitKey, applications.ConsentVersion, true, a.Version)
		if err != nil {
			t.Fatal(err)
		}
		if err := reviews.Assign(ctx, f.credentials["administration"].UserID, a.ID, f.credentials["registry_staff"].UserID, a.Version); err != nil {
			t.Fatal(err)
		}
		a, _, _ = apps.Detail(ctx, session.UserID, a.ID)
		if err := reviews.Review(ctx, f.credentials["registry_staff"].UserID, a.ID, "completed", "Checked", true, a.Version); err != nil {
			t.Fatal(err)
		}
		a, _, _ = apps.Detail(ctx, session.UserID, a.ID)
		return a
	}
	a := checked(student)
	postPlacement(t, f, chair, "/commission/setup", "/commission/setup", url.Values{"members": {f.credentials["registry_staff"].UserID, f.credentials["commandant"].UserID}, "chair": {f.credentials["registry_staff"].UserID}})
	old := postPlacement(t, f, reviewer, "/commission", "/commission/applications/"+a.ID+"/open", url.Values{})
	oldPath := old.Header.Get("Location")
	if _, err := f.app.db.ExecContext(ctx, `UPDATE auth_users SET display_name='Новый председатель <script>TEST</script>' WHERE id='other-reviewer'`); err != nil {
		t.Fatal(err)
	}
	postPlacement(t, f, chair, "/commission/setup", "/commission/setup", url.Values{"members": {f.credentials["administration"].UserID, "other-reviewer"}, "chair": {"other-reviewer"}})
	page := perform(f.app.Handler(), "GET", "/commission/setup", chair, nil, "")
	body := page.Body.String()
	start, end := strings.Index(body, `aria-labelledby="current-committee"`), strings.Index(body, `id="current-committee"`)
	if start < 0 || end < 0 {
		t.Fatal("current roster section missing")
	}
	current := body[start:]
	current = current[:strings.Index(current, "</section>")]
	if !strings.Contains(current, "Новый председатель &lt;script&gt;TEST&lt;/script&gt;") || !strings.Contains(current, "administration (Администрация)") || strings.Contains(current, f.credentials["administration"].UserID) || strings.Contains(current, f.credentials["registry_staff"].UserID) || strings.Contains(body, "<script>TEST</script>") {
		t.Fatal("incorrect current roster or XSS")
	}
	for _, id := range []string{f.credentials["administration"].UserID, "other-reviewer"} {
		if !strings.Contains(body, `name="members" value="`+id+`" checked`) {
			t.Fatal("current member not preselected")
		}
	}
	if !strings.Contains(body, `<option value="other-reviewer" selected>`) {
		t.Fatal("chairman not preselected")
	}
	b := checked(other)
	for _, cookie := range []*http.Cookie{chair, newChair} {
		page = perform(f.app.Handler(), "GET", "/commission", cookie, nil, "")
		if page.Code != 200 || strings.Contains(page.Body.String(), a.Number()) || strings.Contains(page.Body.String(), oldPath) || !strings.Contains(page.Body.String(), b.Number()) {
			t.Fatal("queue access mismatch", page.Code)
		}
		for _, method := range []string{"GET", "HEAD"} {
			if response := perform(f.app.Handler(), method, oldPath, cookie, nil, ""); response.Code != 403 {
				t.Fatal("old roster detail access", response.Code)
			}
		}
	}
	page = perform(f.app.Handler(), "GET", "/commission", chair, nil, "")
	if strings.Contains(page.Body.String(), `/open"`) {
		t.Fatal("non chairman sees unavailable open action")
	}
	page = perform(f.app.Handler(), "GET", "/commission", newChair, nil, "")
	denied := perform(f.app.Handler(), "POST", "/commission/applications/"+a.ID+"/open", newChair, url.Values{"csrf_token": {csrf(t, page)}}, "")
	if denied.Code != 403 || denied.Header().Get("Location") != "" {
		t.Fatal("open leaked inaccessible case", denied.Code)
	}
	response := postPlacement(t, f, newChair, "/commission", "/commission/applications/"+b.ID+"/open", url.Values{"out_of_order": {"Основание"}})
	newPath := response.Header.Get("Location")
	for _, cookie := range []*http.Cookie{chair, newChair} {
		page = perform(f.app.Handler(), "GET", "/commission", cookie, nil, "")
		if page.Code != 200 || !strings.Contains(page.Body.String(), newPath) || strings.Contains(page.Body.String(), oldPath) {
			t.Fatal("visible case list incorrect")
		}
		if detail := perform(f.app.Handler(), "GET", newPath, cookie, nil, ""); detail.Code != 200 {
			t.Fatal("visible case inaccessible", detail.Code)
		}
	}
	if detail := perform(f.app.Handler(), "GET", oldPath, reviewer, nil, ""); detail.Code != 200 {
		t.Fatal("frozen roster lost its own case", detail.Code)
	}
	kk := perform(f.app.Handler(), "GET", "/commission/setup?lang=kk", chair, nil, "")
	if kk.Code != 200 || !strings.Contains(kk.Body.String(), "Комиссияның ағымдағы құрамы") {
		t.Fatal("Kazakh current roster missing")
	}
}
