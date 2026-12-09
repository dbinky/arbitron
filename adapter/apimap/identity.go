package apimap

import (
	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
)

// Token projects metadata; TokenHash is never copied.
func Token(t identity.Token) apidto.Token {
	v := apidto.Token{
		ID:        t.ID.String(),
		Label:     t.Label,
		Prefix:    t.Prefix,
		CreatedAt: t.CreatedAt.Format(apiTime),
	}
	if t.LastUsedAt != nil {
		s := t.LastUsedAt.Format(apiTime)
		v.LastUsedAt = &s
	}
	return v
}

// Tokens projects a list, never nil.
func Tokens(in []identity.Token) []apidto.Token {
	out := make([]apidto.Token, 0, len(in))
	for _, t := range in {
		out = append(out, Token(t))
	}
	return out
}

// TokenCreated is the one-time creation response carrying the plaintext.
func TokenCreated(t identity.Token, plaintext string) apidto.TokenCreated {
	return apidto.TokenCreated{Token: Token(t), Plaintext: plaintext}
}

// User projects a user row; Subject and Email are never copied.
func User(u instance.User) apidto.User {
	return apidto.User{ID: u.ID.String(), Username: u.Username, Role: string(u.Role)}
}

// Users projects a list, never nil.
func Users(in []instance.User) []apidto.User {
	out := make([]apidto.User, 0, len(in))
	for _, u := range in {
		out = append(out, User(u))
	}
	return out
}
