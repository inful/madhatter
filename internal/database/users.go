package database

import (
	"context"
)

// UserNames maps every user's id to their display name. A page that
// shows who decided something loads the names once, instead of asking
// for each one.
func (db *DB) UserNames(ctx context.Context) map[string]string {
	names := map[string]string{}

	users, err := db.queries.ListUsers(ctx)
	if err != nil {
		return names
	}
	for i := range users {
		names[users[i].ID] = users[i].Name
	}
	return names
}
