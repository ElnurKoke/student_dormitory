package applications

import (
	"context"
	"database/sql"
	"strings"
	"time"
	"unicode/utf8"
)

// AcademicYear is the starting year, in the institution's local calendar.
func AcademicYear(now time.Time) int {
	local := now.In(time.FixedZone("Asia/Almaty", 5*60*60))
	y := local.Year()
	if local.Month() < time.September {
		y--
	}
	return y
}
func validReason(s string) bool {
	return utf8.ValidString(s) && strings.TrimSpace(s) != "" && utf8.RuneCountInString(s) <= 2000 && !strings.ContainsRune(s, 0)
}

type CommitteeMember struct {
	ID, Name string
	Chair    bool
}
type CommitteeQueue struct {
	Entries []Ranking
	Cases   []Case
	CanOpen bool
}
type Ranking struct {
	ID                                                                       int64
	ApplicationID, Number, SubmittedAt, Algorithm, Explanation, CalculatedAt string
	Position, AcademicYear                                                   int
}
type Case struct {
	History                                                                                                   []CaseChange
	ID, ApplicationID, ChairID, State, Basis, OutOfOrder, OpenedBy, OpenedAt, ClosedBy, ClosedAt, EffectiveAt string
	ContentRevision, RankingID, Version                                                                       int64
}

func (c Case) URL() string { return "/commission/cases/" + c.ID }
func (c Case) Label() string {
	switch c.State {
	case "draft":
		return "Проект решения"
	case "approved":
		return "Одобрено"
	case "rejected":
		return "Отказано"
	case "revoked":
		return "Право отозвано"
	case "completed":
		return "Процесс завершён"
	}
	return c.State
}

type Vote struct {
	UserID, Value, At string
	Version           int64
}
type CaseChange struct{ ActorID, Action, Value, Basis, At string }
type CaseWorkspace struct {
	DocumentLabels    map[string]string
	Case              Case
	Application       Application
	Reviews           []Review
	Members           []CommitteeMember
	Votes             []Vote
	History           []CaseChange
	Ranking           Ranking
	CanVote, CanClose bool
}
type PlacementStatus struct {
	Rankings []Ranking
	Cases    []Case
}

// PlacementYearTx is the explicit contract consumed by booking. Verification and
// draft decisions never satisfy it. Every caller must pass its mutation's tx.
func (s *Service) PlacementYearTx(ctx context.Context, tx *sql.Tx, user, id string, now time.Time) (int, error) {
	a, err := s.repo.WithTx(tx).Get(ctx, user, id)
	if err != nil {
		return 0, err
	}
	if a.Status != Verified || !a.ProcessOpen || a.AcademicYear != AcademicYear(now) {
		return 0, ErrConflict
	}
	c, err := s.repo.WithTx(tx).CurrentCase(ctx, id)
	if err != nil {
		return 0, err
	}
	if c.State != "approved" || c.EffectiveAt == "" || c.ContentRevision != a.ContentRevision {
		return 0, ErrConflict
	}
	effective, err := time.Parse(time.RFC3339Nano, c.EffectiveAt)
	if err != nil || effective.After(now) {
		return 0, ErrConflict
	}
	return a.AcademicYear, nil
}
func (s *Service) PlacementStatus(ctx context.Context, actor, id string) (PlacementStatus, error) {
	var out PlacementStatus
	err := s.repo.Exclusive(ctx, func(r *Repository, tx *sql.Tx) error {
		if err := s.permissions.AuthorizeTx(ctx, tx, actor, "applications.own", ""); err != nil {
			return err
		}
		if _, err := r.Get(ctx, actor, id); err != nil {
			return err
		}
		var err error
		out.Rankings, err = r.Rankings(ctx, id)
		if err != nil {
			return err
		}
		out.Cases, err = r.Cases(ctx, id)
		if err != nil {
			return err
		}
		for i, c := range out.Cases {
			history, err := r.CaseHistory(ctx, c.ID)
			if err != nil {
				return err
			}
			for _, change := range history {
				if change.Action != "vote" {
					out.Cases[i].History = append(out.Cases[i].History, change)
				}
			}
		}
		return nil
	})
	return out, err
}

func voteLabel(value string) string {
	switch value {
	case "yes":
		return "За"
	case "no":
		return "Против"
	case "abstain":
		return "Воздержался"
	}
	return value
}
func (v Vote) Label() string { return voteLabel(v.Value) }
func (c CaseChange) ResultLabel() string {
	if c.Value == "yes" || c.Value == "no" || c.Value == "abstain" {
		return voteLabel(c.Value)
	}
	return (Case{State: c.Value}).Label()
}
func (c CaseChange) Label() string {
	switch c.Action {
	case "opened":
		return "Рассмотрение открыто"
	case "vote":
		return "Голос сохранён"
	case "finalized":
		return "Итог зафиксирован"
	case "revoked":
		return "Право отозвано"
	case "completed":
		return "Процесс завершён"
	}
	return c.Action
}
