package database

import (
	"context"
	"database/sql"
	"errors"

	"github.com/inful/madhatter/internal/database/sqlc"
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

// DeactivateUserUnlessLastAdmin deactivates a user, refusing when
// that would leave the installation without an administrator.
//
// The guard ("would another admin be left?") and the write are the
// same statement, so SQLite's single writer serializes them: two
// admins who deactivate each other at the same time cannot both read
// "two admins left" and both write. The first statement commits and
// the second one sees that write, so it is refused.
//
// The guard only applies to admins: a regular user is always
// deactivate-able, so the roster can be pruned even when the last
// admin is the only one left.
//
// It returns sql.ErrNoRows when the statement refused (the caller
// answers 403) and the updated row when it wrote.
func (db *DB) DeactivateUserUnlessLastAdmin(ctx context.Context, id string) (sqlc.User, error) {
	user, err := db.queries.DeactivateUserUnlessLastAdmin(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return sqlc.User{}, sql.ErrNoRows
	}
	if err != nil {
		return sqlc.User{}, err
	}
	return user, nil
}

// moveAccountToAddress moves the login account whose address is
// oldAddress to newAddress, inside the caller's transaction.
//
// The account and the team member are linked by the address, and the
// session carries the account: a session resolves the member through
// the account's address, so an account left on an address the member
// no longer has resolves to no member at all.
//
// The statement is not a typed query: it writes the account row the
// address identifies, and the address is the only key the two tables
// share. A member without a login account simply has no row to move.
func moveAccountToAddress(ctx context.Context, tx *sql.Tx, oldAddress, newAddress string) error {
	_, err := tx.ExecContext(ctx,
		"UPDATE users SET email = ?, updated_at = CURRENT_TIMESTAMP WHERE email = ?",
		newAddress, oldAddress)
	return err
}
