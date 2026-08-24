package database

// AdminEmails returns every current admin's email address -- anyone holding
// an "admin" models.UserRole row, regardless of which granular scopes (see
// models.AdminScopes) they additionally have. Used by handlers.notifyAdmin
// and surveillance's suspicious-activity alert so an admin-facing notice
// actually reaches every admin instead of one hardcoded address --
// config.AppConfig.EarlyAccessOwnerEmail is a separate setting (the
// early-access allowlist bypass address), not an admin roster, and using it
// as a stand-in for "the admins" meant a second admin account never got
// these emails at all.
func AdminEmails() ([]string, error) {
	var emails []string
	err := DB.Table("users").
		Joins("JOIN user_roles ON user_roles.user_id = users.id").
		Where("user_roles.role = ? AND users.email != ?", "admin", "").
		Pluck("users.email", &emails).Error
	return emails, err
}
