package httpserver

import (
	"context"
	"fmt"
	"html/template"
	"strings"
)

// These directories format references already selected by an authorized handler.
// They are internal read contracts, never HTTP lookup endpoints.
type UserReferences interface {
	UserReference(context.Context, string) (name string, roles []string, err error)
}

type ApplicationReferences interface {
	ApplicationReference(context.Context, string) (number int64, authorID, authorName string, err error)
}

func (r *Renderer) referenceFuncs(ctx context.Context, lang string) template.FuncMap {
	type user struct {
		name  string
		roles []string
	}
	users := make(map[string]user)
	applications := make(map[string]string)
	lookup := func(id string) (user, error) {
		if u, ok := users[id]; ok {
			return u, nil
		}
		var u user
		var err error
		if id != "" && r.users != nil {
			u.name, u.roles, err = r.users.UserReference(ctx, id)
		}
		if err != nil {
			return u, err
		}
		if u.name == "" {
			u.name = translate(lang, "Пользователь недоступен")
		}
		users[id] = u
		return u, nil
	}
	return template.FuncMap{
		"user": func(id string) (string, error) {
			if id == "" {
				return "—", nil
			}
			u, err := lookup(id)
			if err != nil {
				return "", err
			}
			roles := make([]string, 0, len(u.roles))
			for _, role := range u.roles {
				roles = append(roles, translate(lang, role))
			}
			if len(roles) == 0 {
				roles = append(roles, translate(lang, "Роли не назначены"))
			}
			return u.name + " (" + strings.Join(roles, ", ") + ")", nil
		},
		"application": func(id string) (string, error) {
			if label, ok := applications[id]; ok {
				return label, nil
			}
			if r.applications == nil {
				return translate(lang, "Заявление"), nil
			}
			number, authorID, authorName, err := r.applications.ApplicationReference(ctx, id)
			if err != nil {
				return "", err
			}
			if strings.TrimSpace(authorName) == "" {
				u, err := lookup(authorID)
				if err != nil {
					return "", err
				}
				authorName = u.name
			}
			label := translate(lang, "Черновик заявления")
			if number != 0 {
				label = fmt.Sprintf("%s APP-%08d", translate(lang, "Заявление"), number)
			}
			label += " (" + authorName + ")"
			applications[id] = label
			return label, nil
		},
	}
}
