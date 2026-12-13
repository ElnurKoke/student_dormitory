package applications

import (
	"io"
	"net/http"
	"strconv"
	"student_dormitory/internal/modules/auth"
	"student_dormitory/internal/platform/httpserver"
)

type CommitteeHandler struct {
	*Handler
	c         *CommitteeService
	documents *DocumentService
}

func NewCommitteeHandler(c *CommitteeService, docs *DocumentService, a ActorSource, r *httpserver.Renderer) *CommitteeHandler {
	return &CommitteeHandler{NewHandler(c.s, a, r), c, docs}
}

type committeeCandidate struct {
	auth.User
	Selected, Chair bool
}
type committeeView struct {
	CanOpen                 bool
	Members                 []CommitteeMember
	Candidates              []committeeCandidate
	Queue                   []Ranking
	Cases                   []Case
	Workspace               CaseWorkspace
	Setup, Detail, Protocol bool
}

func (h *CommitteeHandler) page(w http.ResponseWriter, r *http.Request, v committeeView) {
	token, err := h.actor.CSRFToken(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.renderer.Render(w, r, 200, "commission", httpserver.Page{Title: "Комиссия", CSRFToken: token, Data: v})
}
func (h *CommitteeHandler) Setup(w http.ResponseWriter, r *http.Request) {
	actor, err := h.actor.ActorID(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if r.Method == "POST" {
		if err := h.c.Configure(r.Context(), actor, r.PostForm["members"], r.PostForm.Get("chair")); err != nil {
			h.fail(w, r, err)
			return
		}
		http.Redirect(w, r, "/commission/setup", 303)
		return
	}
	m, c, err := h.c.Setup(r.Context(), actor)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	v := committeeView{Members: m, Setup: true}
	for _, user := range c {
		candidate := committeeCandidate{User: user}
		for _, member := range m {
			if member.ID == user.ID {
				candidate.Selected = true
				candidate.Chair = member.Chair
			}
		}
		v.Candidates = append(v.Candidates, candidate)
	}
	h.page(w, r, v)
}
func (h *CommitteeHandler) Queue(w http.ResponseWriter, r *http.Request) {
	actor, err := h.actor.ActorID(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	q, err := h.c.Queue(r.Context(), actor)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.page(w, r, committeeView{Queue: q.Entries, Cases: q.Cases, CanOpen: q.CanOpen})
}
func (h *CommitteeHandler) Open(w http.ResponseWriter, r *http.Request) {
	actor, err := h.actor.ActorID(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	c, err := h.c.Open(r.Context(), actor, r.PathValue("applicationID"), r.PostForm.Get("out_of_order"))
	if err != nil {
		h.committeeFail(w, r, err)
		return
	}
	http.Redirect(w, r, c.URL(), 303)
}
func (h *CommitteeHandler) Detail(w http.ResponseWriter, r *http.Request) {
	actor, err := h.actor.ActorID(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	v, err := h.c.Workspace(r.Context(), actor, r.PathValue("caseID"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.page(w, r, committeeView{Workspace: v, Detail: true, Protocol: r.URL.Query().Get("print") == "1"})
}
func (h *CommitteeHandler) Change(w http.ResponseWriter, r *http.Request) {
	actor, err := h.actor.ActorID(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	n, err := version(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	id := r.PathValue("caseID")
	switch r.PathValue("action") {
	case "vote":
		err = h.c.Vote(r.Context(), actor, id, r.PostForm.Get("vote"), n)
	case "finalize":
		err = h.c.Finalize(r.Context(), actor, id, r.PostForm.Get("basis"), n)
	case "end":
		err = h.c.End(r.Context(), actor, id, r.PostForm.Get("state"), r.PostForm.Get("basis"), n)
	default:
		err = ErrNotFound
	}
	if err != nil {
		h.committeeFail(w, r, err)
		return
	}
	http.Redirect(w, r, "/commission/cases/"+id, 303)
}
func (h *CommitteeHandler) committeeFail(w http.ResponseWriter, r *http.Request, err error) {
	if err == ErrValidation || err == ErrConflict {
		status := 422
		if err == ErrConflict {
			status = 409
		}
		h.renderer.Render(w, r, status, "error", httpserver.Page{Title: "Проверьте решение комиссии", Status: status, Message: "Обновите рассмотрение. Для закрытия нужны кворум и основание; рассмотрение вне очереди требует отдельного объяснения."})
		return
	}
	h.fail(w, r, err)
}
func (h *CommitteeHandler) Download(w http.ResponseWriter, r *http.Request) {
	actor, err := h.actor.ActorID(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	d, reader, err := h.documents.OpenCommission(r.Context(), actor, r.PathValue("caseID"), r.PathValue("versionID"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	defer reader.Close()
	ext := map[string]string{"application/pdf": ".pdf", "image/jpeg": ".jpg", "image/png": ".png"}[d.MediaType]
	w.Header().Set("Content-Type", d.MediaType)
	w.Header().Set("Content-Disposition", `attachment; filename="document`+ext+`"`)
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Length", strconv.FormatInt(d.ByteSize, 10))
	if r.Method != "HEAD" {
		if _, err := io.CopyN(w, reader, d.ByteSize); err != nil {
			panic(http.ErrAbortHandler)
		}
	}
}
