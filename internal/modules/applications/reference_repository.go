package applications

import "context"

// ApplicationReference exposes only the caption of an already authorized
// application, without its text, documents, contact details or submission key.
func (r *Repository) ApplicationReference(ctx context.Context, id string) (number int64, authorID, authorName string, err error) {
	err = r.q.QueryRowContext(ctx, `SELECT COALESCE(r.number,0),a.user_id,
		COALESCE(json_extract(a.fields_json,'$.Name.Value'),'')
		FROM applications a LEFT JOIN application_registrations r ON r.application_id=a.id
		WHERE a.id=?`, id).Scan(&number, &authorID, &authorName)
	return
}
