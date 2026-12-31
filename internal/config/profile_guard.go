package config

// ProfileGuardConfig configures the warning-only check that inspects changed
// Salesforce profiles (*.profile-meta.xml) for objectPermissions,
// fieldPermissions, and classAccesses differences between origin/<target> and
// HEAD.
//
// Enabled is a *bool so Load can default it to true when omitted while keeping
// a bare Config{} literal (used by tests that do not call Load) disabled.
type ProfileGuardConfig struct {
	Enabled *bool `yaml:"enabled"`
}

// IsEnabled reports whether Profile Guard is active. A nil Enabled (bare
// Config{} literal) resolves to false; Load defaults omitted Enabled to true.
func (c ProfileGuardConfig) IsEnabled() bool {
	return c.Enabled != nil && *c.Enabled
}
