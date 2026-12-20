package auth

import "errors"

var (
	ErrProviderNotFound      = errors.New("auth: provider not found")
	ErrInvalidSession        = errors.New("auth: invalid or expired session")
	ErrTokenExchange         = errors.New("auth: token exchange failed")
	ErrUserInfo              = errors.New("auth: failed to retrieve user info")
	ErrGroupMembershipDenied = errors.New("auth: user is not a member of the required group")
)
