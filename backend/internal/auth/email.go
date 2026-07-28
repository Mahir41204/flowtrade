package auth

import "strings"

// NormalizeEmail lower-cases and trims an email address before it is stored
// or looked up.
//
// models.User.Email has a unique index, and without normalization that index
// treats "User@example.com" and "user@example.com" as different accounts.
// Two concrete failures came out of that: a user who signed up with one
// casing and later typed another simply could not log in (the lookup is an
// exact match), and the "user already exists" guard could be walked straight
// past by varying capitalisation, giving one person several accounts on the
// same address -- which matters for a platform that gates real-money trading
// on a per-account KYC record.
//
// Only the domain is truly case-insensitive per RFC 5321; the local part
// technically is not. Every mail provider a retail user will actually have
// treats it as case-insensitive anyway, and matching that expectation is far
// more useful here than honouring a distinction nobody implements.
func NormalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}
