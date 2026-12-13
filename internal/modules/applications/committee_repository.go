package applications

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

func (r *Repository) Committee(ctx context.Context) ([]CommitteeMember, error) {
	rows, err := r.q.QueryContext(ctx, `SELECT user_id,chair FROM commission_members ORDER BY chair DESC,user_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CommitteeMember
	for rows.Next() {
		var m CommitteeMember
		if err := rows.Scan(&m.ID, &m.Chair); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
func (r *Repository) SaveCommittee(ctx context.Context, members []string, chair string) error {
	if _, err := r.q.ExecContext(ctx, `DELETE FROM commission_members`); err != nil {
		return err
	}
	for _, id := range members {
		if _, err := r.q.ExecContext(ctx, `INSERT INTO commission_members(user_id,chair) VALUES (?,?)`, id, id == chair); err != nil {
			return err
		}
	}
	return nil
}
func (r *Repository) Verified(ctx context.Context, year int) ([]Application, error) {
	return r.verified(ctx, year, false)
}

// UnopenedVerified excludes considerations owned by an already frozen roster.
// Those are listed separately by VisibleCases, under the same membership rule
// that protects their detail and documents.
func (r *Repository) UnopenedVerified(ctx context.Context, year int) ([]Application, error) {
	return r.verified(ctx, year, true)
}
func (r *Repository) verified(ctx context.Context, year int, unopened bool) ([]Application, error) {
	rows, err := r.q.QueryContext(ctx, `SELECT `+columns+` FROM applications a JOIN application_registrations r ON r.application_id=a.id WHERE a.status='verified' AND a.process_open=1 AND a.academic_year=? AND NOT EXISTS(SELECT 1 FROM commission_cases c WHERE c.application_id=a.id AND c.state<>'draft') AND (?=0 OR NOT EXISTS(SELECT 1 FROM commission_cases c WHERE c.application_id=a.id AND c.state='draft')) ORDER BY substr(a.submitted_at,1,19),substr(rtrim(substr(a.submitted_at,21),'Z')||'000000000',1,9),r.number`, year, unopened)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Application
	for rows.Next() {
		a, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
func (r *Repository) Application(ctx context.Context, id string) (Application, error) {
	return scan(r.q.QueryRowContext(ctx, `SELECT `+columns+` FROM applications a LEFT JOIN application_registrations r ON r.application_id=a.id WHERE a.id=?`, id))
}
func (r *Repository) InsertRanking(ctx context.Context, a Application, position int, at string) (Ranking, error) {
	v := Ranking{ApplicationID: a.ID, Number: a.Number(), SubmittedAt: a.SubmittedAt, Algorithm: "fifo-v1", Position: position, AcademicYear: a.AcademicYear, CalculatedAt: at, Explanation: "Первоначальная подача; при равенстве — регистрационный номер"}
	res, err := r.q.ExecContext(ctx, `INSERT INTO application_rankings(application_id,algorithm,academic_year,submitted_at,registration,position,explanation,calculated_at) VALUES (?,?,?,?,?,?,?,?)`, a.ID, v.Algorithm, a.AcademicYear, a.SubmittedAt, a.Registration, position, v.Explanation, at)
	if err != nil {
		return v, err
	}
	v.ID, err = res.LastInsertId()
	return v, err
}
func (r *Repository) Rankings(ctx context.Context, id string) ([]Ranking, error) {
	rows, err := r.q.QueryContext(ctx, `SELECT id,application_id,algorithm,academic_year,submitted_at,registration,position,explanation,calculated_at FROM application_rankings WHERE application_id=? ORDER BY id DESC`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Ranking
	for rows.Next() {
		var v Ranking
		var num int64
		if err := rows.Scan(&v.ID, &v.ApplicationID, &v.Algorithm, &v.AcademicYear, &v.SubmittedAt, &num, &v.Position, &v.Explanation, &v.CalculatedAt); err != nil {
			return nil, err
		}
		v.Number = fmt.Sprintf("APP-%08d", num)
		out = append(out, v)
	}
	return out, rows.Err()
}

const caseColumns = `id,application_id,content_revision,ranking_id,chair_id,state,basis,out_of_order,opened_by,opened_at,COALESCE(closed_by,''),closed_at,effective_at,version`

func scanCase(row interface{ Scan(...any) error }) (Case, error) {
	var c Case
	err := row.Scan(&c.ID, &c.ApplicationID, &c.ContentRevision, &c.RankingID, &c.ChairID, &c.State, &c.Basis, &c.OutOfOrder, &c.OpenedBy, &c.OpenedAt, &c.ClosedBy, &c.ClosedAt, &c.EffectiveAt, &c.Version)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return c, err
}
func (r *Repository) Case(ctx context.Context, id string) (Case, error) {
	return scanCase(r.q.QueryRowContext(ctx, `SELECT `+caseColumns+` FROM commission_cases WHERE id=?`, id))
}
func (r *Repository) CurrentCase(ctx context.Context, id string) (Case, error) {
	return scanCase(r.q.QueryRowContext(ctx, `SELECT `+caseColumns+` FROM commission_cases WHERE application_id=? AND state IN ('draft','approved')`, id))
}
func (r *Repository) Cases(ctx context.Context, id string) ([]Case, error) {
	rows, err := r.q.QueryContext(ctx, `SELECT `+caseColumns+` FROM commission_cases WHERE application_id=? ORDER BY opened_at DESC,id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Case
	for rows.Next() {
		c, err := scanCase(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
func (r *Repository) InsertCase(ctx context.Context, c Case, members []CommitteeMember) error {
	if _, err := r.q.ExecContext(ctx, `INSERT INTO commission_cases(id,application_id,content_revision,ranking_id,chair_id,state,out_of_order,opened_by,opened_at) VALUES (?,?,?,?,?,'draft',?,?,?)`, c.ID, c.ApplicationID, c.ContentRevision, c.RankingID, c.ChairID, c.OutOfOrder, c.OpenedBy, c.OpenedAt); err != nil {
		return err
	}
	for _, m := range members {
		if _, err := r.q.ExecContext(ctx, `INSERT INTO commission_case_members VALUES (?,?)`, c.ID, m.ID); err != nil {
			return err
		}
	}
	return nil
}
func (r *Repository) CaseMembers(ctx context.Context, id string) ([]CommitteeMember, error) {
	rows, err := r.q.QueryContext(ctx, `SELECT user_id FROM commission_case_members WHERE case_id=? ORDER BY user_id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CommitteeMember
	for rows.Next() {
		var m CommitteeMember
		if err := rows.Scan(&m.ID); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
func (r *Repository) Votes(ctx context.Context, id string) ([]Vote, error) {
	rows, err := r.q.QueryContext(ctx, `SELECT user_id,value,version,occurred_at FROM commission_votes WHERE case_id=? ORDER BY user_id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Vote
	for rows.Next() {
		var v Vote
		if err := rows.Scan(&v.UserID, &v.Value, &v.Version, &v.At); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (r *Repository) Vote(ctx context.Context, c Case, actor, value, at string) error {
	res, err := r.q.ExecContext(ctx, `UPDATE commission_cases SET version=version+1 WHERE id=? AND version=? AND state='draft'`, c.ID, c.Version)
	if err = changed(res, err); err != nil {
		return err
	}
	_, err = r.q.ExecContext(ctx, `INSERT INTO commission_votes(case_id,user_id,value,version,occurred_at) VALUES (?,?,?,1,?) ON CONFLICT(case_id,user_id) DO UPDATE SET value=excluded.value,version=commission_votes.version+1,occurred_at=excluded.occurred_at`, c.ID, actor, value, at)
	return err
}
func (r *Repository) SaveCase(ctx context.Context, c Case, previous int64) error {
	res, err := r.q.ExecContext(ctx, `UPDATE commission_cases SET state=?,basis=?,closed_by=NULLIF(?,''),closed_at=?,effective_at=?,version=version+1 WHERE id=? AND version=?`, c.State, c.Basis, c.ClosedBy, c.ClosedAt, c.EffectiveAt, c.ID, previous)
	return changed(res, err)
}
func (r *Repository) CaseHistory(ctx context.Context, id string) ([]CaseChange, error) {
	rows, err := r.q.QueryContext(ctx, `SELECT actor_id,action,value,basis,occurred_at FROM commission_history WHERE case_id=? ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CaseChange
	for rows.Next() {
		var h CaseChange
		if err := rows.Scan(&h.ActorID, &h.Action, &h.Value, &h.Basis, &h.At); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}
func (r *Repository) AddCaseHistory(ctx context.Context, c Case, actor, action, value, basis, at string) error {
	_, err := r.q.ExecContext(ctx, `INSERT INTO commission_history(case_id,actor_id,action,value,basis,occurred_at) VALUES (?,?,?,?,?,?)`, c.ID, actor, action, value, basis, at)
	return err
}
func (r *Repository) PlacementNotify(ctx context.Context, user, id, kind, key, at string) error {
	_, err := r.q.ExecContext(ctx, `INSERT INTO placement_notifications(user_id,application_id,kind,event_key,created_at) VALUES (?,?,?,?,?) ON CONFLICT(event_key) DO NOTHING`, user, id, kind, key, at)
	return err
}
func (r *Repository) VisibleCases(ctx context.Context, actor string, out *[]Case) error {
	rows, err := r.q.QueryContext(ctx, `SELECT `+caseColumns+` FROM commission_cases WHERE id IN (SELECT case_id FROM commission_case_members WHERE user_id=?) ORDER BY opened_at DESC`, actor)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		c, err := scanCase(rows)
		if err != nil {
			return err
		}
		*out = append(*out, c)
	}
	return rows.Err()
}
