package auth

import "context"

// UserReference returns only display fields, including disabled historical
// actors. Callers must first authorize the record that contains the reference.
func (r *Repository) UserReference(ctx context.Context, id string) (string, []string, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT u.display_name, COALESCE(r.name,'')
		FROM auth_users u LEFT JOIN auth_user_roles ur ON ur.user_id=u.id
		LEFT JOIN auth_roles r ON r.id=ur.role_id WHERE u.id=? ORDER BY r.name`, id)
	if err != nil {
		return "", nil, err
	}
	defer rows.Close()
	var name string
	var roles []string
	for rows.Next() {
		var role string
		if err := rows.Scan(&name, &role); err != nil {
			return "", nil, err
		}
		if role != "" {
			roles = append(roles, role)
		}
	}
	if err := rows.Err(); err != nil {
		return "", nil, err
	}
	if name == "" {
		switch id {
		case "system:bookings", "system:dev-users", "system:eds-account", "system:demo-data":
			return "Система", []string{"Автоматическая операция"}, nil
		}
	}
	return name, roles, nil
}
