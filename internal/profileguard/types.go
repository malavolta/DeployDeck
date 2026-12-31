// Package profileguard compares Salesforce profile XML files
// (*.profile-meta.xml) between origin/<target> and HEAD to warn when object,
// field, or Apex class permissions change. Pure Go (encoding/xml); no external
// tools required.
package profileguard

// Change kinds reported for a permission entry.
const (
	KindAdded    = "added"
	KindRemoved  = "removed"
	KindModified = "modified"
)

// Permission categories monitored in *.profile-meta.xml.
const (
	CategoryObject = "objectPermissions"
	CategoryField  = "fieldPermissions"
	CategoryClass  = "classAccesses"
)

// PermissionChange describes one added, removed, or modified permission entry.
type PermissionChange struct {
	File     string `json:"file"`
	Category string `json:"category"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Detail   string `json:"detail"`
}

// CheckRequest identifies the repository and target branch to compare against.
type CheckRequest struct {
	GitRoot      string
	ProjectDir   string
	TargetBranch string
}

// CheckResult summarizes a profile permission check run.
type CheckResult struct {
	ProfilesScanned int                `json:"profilesScanned"`
	Changes         []PermissionChange `json:"changes,omitempty"`
}

// HasChanges reports whether any monitored permission changed.
func (r CheckResult) HasChanges() bool {
	return len(r.Changes) > 0
}
