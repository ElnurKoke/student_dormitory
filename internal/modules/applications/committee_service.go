package applications

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"student_dormitory/internal/modules/audit"
	"student_dormitory/internal/modules/auth"
	"time"
)

type CommitteeDirectory interface {
	ReviewerDirectory
	User(context.Context, string) (auth.User, error)
}
type CommitteeService struct {
	s         *Service
	directory CommitteeDirectory
}

func NewCommitteeService(s *Service, d CommitteeDirectory) *CommitteeService {
	return &CommitteeService{s, d}
}
func (r *Repository) RefreshRankings(ctx context.Context, year int) error {
	list, err := r.Verified(ctx, year)
	if err != nil {
		return err
	}
	for i, a := range list {
		if _, err := r.InsertRanking(ctx, a, i+1, timestamp()); err != nil {
			return err
		}
	}
	return nil
}
func (s *CommitteeService) Setup(ctx context.Context, actor string) ([]CommitteeMember, []auth.User, error) {
	if err := s.s.permissions.Authorize(ctx, actor, "commission.manage", ""); err != nil {
		return nil, nil, err
	}
	m, err := s.s.repo.Committee(ctx)
	if err != nil {
		return nil, nil, err
	}
	u, err := s.directory.UsersWithPermission(ctx, "commission.vote")
	if err != nil {
		return nil, nil, err
	}
	for i, member := range m {
		account, err := s.directory.User(ctx, member.ID)
		if errors.Is(err, sql.ErrNoRows) {
			m[i].Name = member.ID
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		m[i].Name = account.DisplayName
	}
	return m, u, nil
}
func (s *CommitteeService) Configure(ctx context.Context, actor string, members []string, chair string) error {
	seen := map[string]bool{}
	for _, id := range members {
		if id == "" || seen[id] {
			return ErrValidation
		}
		seen[id] = true
	}
	if !seen[chair] {
		return ErrValidation
	}
	return s.s.audit.RecordChange(ctx, func(ctx context.Context, tx *sql.Tx) (audit.Event, error) {
		if err := s.s.permissions.AuthorizeTx(ctx, tx, actor, "commission.manage", ""); err != nil {
			return audit.Event{}, err
		}
		for _, id := range members {
			if err := s.s.permissions.AuthorizeTx(ctx, tx, id, "commission.vote", ""); err != nil {
				return audit.Event{}, err
			}
		}
		if err := s.s.repo.WithTx(tx).SaveCommittee(ctx, members, chair); err != nil {
			return audit.Event{}, err
		}
		return event(actor, "commission", "membership", "configured"), nil
	})
}
func (s *CommitteeService) authorize(ctx context.Context, tx *sql.Tx, actor string) error {
	return s.s.permissions.AuthorizeTx(ctx, tx, actor, "commission.vote", "")
}
func (s *CommitteeService) Queue(ctx context.Context, actor string) (CommitteeQueue, error) {
	var out CommitteeQueue
	err := s.s.repo.Exclusive(ctx, func(r *Repository, tx *sql.Tx) error {
		if err := s.authorize(ctx, tx, actor); err != nil {
			return err
		}
		members, err := r.Committee(ctx)
		if err != nil {
			return err
		}
		if !member(members, actor) {
			return auth.ErrForbidden
		}
		for _, m := range members {
			if m.ID == actor {
				out.CanOpen = m.Chair
			}
		}
		list, err := r.UnopenedVerified(ctx, AcademicYear(time.Now()))
		if err != nil {
			return err
		}
		for _, a := range list {
			ranks, err := r.Rankings(ctx, a.ID)
			if err != nil {
				return err
			}
			if len(ranks) > 0 {
				out.Entries = append(out.Entries, ranks[0])
			}
		}
		return r.VisibleCases(ctx, actor, &out.Cases)
	})
	return out, err
}
func member(ms []CommitteeMember, id string) bool {
	for _, m := range ms {
		if m.ID == id {
			return true
		}
	}
	return false
}
func (s *CommitteeService) Open(ctx context.Context, actor, id, explanation string) (Case, error) {
	var out Case
	explanation = strings.TrimSpace(explanation)
	err := s.s.audit.RecordChange(ctx, func(ctx context.Context, tx *sql.Tx) (audit.Event, error) {
		if err := s.authorize(ctx, tx, actor); err != nil {
			return audit.Event{}, err
		}
		r := s.s.repo.WithTx(tx)
		ms, err := r.Committee(ctx)
		if err != nil {
			return audit.Event{}, err
		}
		chair := ""
		for _, m := range ms {
			if m.Chair {
				chair = m.ID
			}
			if err := s.authorize(ctx, tx, m.ID); err != nil {
				return audit.Event{}, err
			}
		}
		if chair != actor {
			return audit.Event{}, auth.ErrForbidden
		}
		existing, err := r.CurrentCase(ctx, id)
		if err == nil {
			snapshot, err := r.CaseMembers(ctx, existing.ID)
			if err != nil {
				return audit.Event{}, err
			}
			if !member(snapshot, actor) {
				return audit.Event{}, auth.ErrForbidden
			}
			out = existing
			return audit.Event{}, errReplay
		}
		if !errors.Is(err, ErrNotFound) {
			return audit.Event{}, err
		}
		list, err := r.Verified(ctx, AcademicYear(time.Now()))
		if err != nil {
			return audit.Event{}, err
		}
		position := 0
		var a Application
		for i, v := range list {
			if v.ID == id {
				position = i + 1
				a = v
				break
			}
		}
		if position == 0 {
			return audit.Event{}, ErrConflict
		}
		if (position > 1 && !validReason(explanation)) || (explanation != "" && !validReason(explanation)) {
			return audit.Event{}, ErrValidation
		}
		rank, err := r.InsertRanking(ctx, a, position, timestamp())
		if err != nil {
			return audit.Event{}, err
		}
		caseID, err := newID()
		if err != nil {
			return audit.Event{}, err
		}
		out = Case{ID: caseID, ApplicationID: id, ChairID: chair, State: "draft", ContentRevision: a.ContentRevision, RankingID: rank.ID, OutOfOrder: explanation, OpenedBy: actor, OpenedAt: timestamp(), Version: 1}
		if err := r.InsertCase(ctx, out, ms); err != nil {
			return audit.Event{}, err
		}
		if err := r.AddCaseHistory(ctx, out, actor, "opened", "draft", explanation, out.OpenedAt); err != nil {
			return audit.Event{}, err
		}
		return event(actor, "commission_case", out.ID, "opened"), nil
	})
	if errors.Is(err, errReplay) {
		err = nil
	}
	return out, err
}
func (s *CommitteeService) Workspace(ctx context.Context, actor, id string) (CaseWorkspace, error) {
	var w CaseWorkspace
	err := s.s.repo.Exclusive(ctx, func(r *Repository, tx *sql.Tx) error {
		if err := s.authorize(ctx, tx, actor); err != nil {
			return err
		}
		var err error
		w.Case, err = r.Case(ctx, id)
		if err != nil {
			return err
		}
		w.Members, err = r.CaseMembers(ctx, id)
		if err != nil {
			return err
		}
		if !member(w.Members, actor) {
			return auth.ErrForbidden
		}
		w.Application, err = r.Application(ctx, w.Case.ApplicationID)
		if err != nil {
			return err
		}
		w.Reviews, err = r.Reviews(ctx, w.Case.ApplicationID)
		if err != nil {
			return err
		}
		documents, err := r.Documents(ctx, w.Case.ApplicationID)
		if err != nil {
			return err
		}
		w.DocumentLabels = make(map[string]string, len(documents))
		for _, document := range documents {
			w.DocumentLabels[document.ID] = document.Label
		}
		w.Votes, err = r.Votes(ctx, id)
		if err != nil {
			return err
		}
		w.History, err = r.CaseHistory(ctx, id)
		if err != nil {
			return err
		}
		rs, err := r.Rankings(ctx, w.Case.ApplicationID)
		if err != nil {
			return err
		}
		for _, rank := range rs {
			if rank.ID == w.Case.RankingID {
				w.Ranking = rank
			}
		}
		w.CanVote = w.Case.State == "draft"
		w.CanClose = w.Case.ChairID == actor
		return nil
	})
	return w, err
}
func (s *CommitteeService) Vote(ctx context.Context, actor, id, value string, version int64) error {
	if value != "yes" && value != "no" && value != "abstain" {
		return ErrValidation
	}
	return s.s.audit.RecordChange(ctx, func(ctx context.Context, tx *sql.Tx) (audit.Event, error) {
		if err := s.authorize(ctx, tx, actor); err != nil {
			return audit.Event{}, err
		}
		r := s.s.repo.WithTx(tx)
		c, err := r.Case(ctx, id)
		if err != nil {
			return audit.Event{}, err
		}
		ms, err := r.CaseMembers(ctx, id)
		if err != nil {
			return audit.Event{}, err
		}
		if !member(ms, actor) {
			return audit.Event{}, auth.ErrForbidden
		}
		if c.State != "draft" || c.Version != version {
			return audit.Event{}, ErrConflict
		}
		at := timestamp()
		if err := r.Vote(ctx, c, actor, value, at); err != nil {
			return audit.Event{}, err
		}
		if err := r.AddCaseHistory(ctx, c, actor, "vote", value, "", at); err != nil {
			return audit.Event{}, err
		}
		return event(actor, "commission_case", id, "vote"), nil
	})
}
func (s *CommitteeService) Finalize(ctx context.Context, actor, id, basis string, version int64) error {
	basis = strings.TrimSpace(basis)
	if !validReason(basis) {
		return ErrValidation
	}
	return s.s.audit.RecordChange(ctx, func(ctx context.Context, tx *sql.Tx) (audit.Event, error) {
		if err := s.authorize(ctx, tx, actor); err != nil {
			return audit.Event{}, err
		}
		r := s.s.repo.WithTx(tx)
		c, err := r.Case(ctx, id)
		if err != nil {
			return audit.Event{}, err
		}
		if c.ChairID != actor {
			return audit.Event{}, auth.ErrForbidden
		}
		if c.State != "draft" || c.Version != version {
			return audit.Event{}, ErrConflict
		}
		ms, err := r.CaseMembers(ctx, id)
		if err != nil {
			return audit.Event{}, err
		}
		vs, err := r.Votes(ctx, id)
		if err != nil {
			return audit.Event{}, err
		}
		if len(vs)*2 <= len(ms) {
			return audit.Event{}, ErrConflict
		}
		yes := 0
		for _, v := range vs {
			if v.Value == "yes" {
				yes++
			}
		}
		a, err := r.Application(ctx, c.ApplicationID)
		if err != nil {
			return audit.Event{}, err
		}
		if a.Status != Verified || !a.ProcessOpen || a.ContentRevision != c.ContentRevision || a.AcademicYear != AcademicYear(time.Now()) {
			return audit.Event{}, ErrConflict
		}
		c.State = "rejected"
		if yes*2 > len(vs) {
			c.State = "approved"
		}
		at := timestamp()
		c.Basis = basis
		c.ClosedBy = actor
		c.ClosedAt = at
		if c.State == "approved" {
			c.EffectiveAt = at
		} else {
			a.ProcessOpen = false
		}
		if err := r.SaveCase(ctx, c, version); err != nil {
			return audit.Event{}, err
		}
		previous := a.Version
		a.Version++
		if err := r.Update(ctx, a, previous); err != nil {
			return audit.Event{}, err
		}
		if err := r.AddHistoryAs(ctx, a, actor, "decision_"+c.State, at, "", c.State); err != nil {
			return audit.Event{}, err
		}
		if err := r.AddCaseHistory(ctx, c, actor, "finalized", c.State, basis, at); err != nil {
			return audit.Event{}, err
		}
		if err := r.PlacementNotify(ctx, a.UserID, a.ID, "decision_"+c.State, c.ID+":final", at); err != nil {
			return audit.Event{}, err
		}
		if err := r.RefreshRankings(ctx, a.AcademicYear); err != nil {
			return audit.Event{}, err
		}
		return event(actor, "commission_case", id, "decision_"+c.State), nil
	})
}
func (s *CommitteeService) End(ctx context.Context, actor, id, state, basis string, version int64) error {
	if (state != "revoked" && state != "completed") || !validReason(basis) {
		return ErrValidation
	}
	return s.s.audit.RecordChange(ctx, func(ctx context.Context, tx *sql.Tx) (audit.Event, error) {
		if err := s.authorize(ctx, tx, actor); err != nil {
			return audit.Event{}, err
		}
		r := s.s.repo.WithTx(tx)
		c, err := r.Case(ctx, id)
		if err != nil {
			return audit.Event{}, err
		}
		if actor != c.ChairID {
			return audit.Event{}, auth.ErrForbidden
		}
		if c.State != "approved" || c.Version != version {
			return audit.Event{}, ErrConflict
		}
		c.State = state
		if err := r.SaveCase(ctx, c, version); err != nil {
			return audit.Event{}, err
		}
		a, err := r.Application(ctx, c.ApplicationID)
		if err != nil {
			return audit.Event{}, err
		}
		previous := a.Version
		a.Version++
		a.ProcessOpen = false
		at := timestamp()
		if err := r.Update(ctx, a, previous); err != nil {
			return audit.Event{}, err
		}
		if err := r.AddHistoryAs(ctx, a, actor, state, at, "", state); err != nil {
			return audit.Event{}, err
		}
		if err := r.AddCaseHistory(ctx, c, actor, state, state, basis, at); err != nil {
			return audit.Event{}, err
		}
		if err := r.PlacementNotify(ctx, a.UserID, a.ID, "decision_"+state, c.ID+":"+strconv.FormatInt(version, 10), at); err != nil {
			return audit.Event{}, err
		}
		return event(actor, "commission_case", id, state), nil
	})
}
