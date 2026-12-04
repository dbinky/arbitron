package apidto

// Token is metadata only: never a hash or plaintext.
type Token struct {
	ID         string  `json:"id"`
	Label      string  `json:"label"`
	Prefix     string  `json:"prefix"`
	CreatedAt  string  `json:"created_at"`
	LastUsedAt *string `json:"last_used_at,omitempty"`
}

// TokenCreated is the one-time response containing the plaintext.
type TokenCreated struct {
	Token     Token  `json:"token"`
	Plaintext string `json:"plaintext"`
}

// User is the admin user row, without subject or email.
type User struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Role     string `json:"role"`
}
