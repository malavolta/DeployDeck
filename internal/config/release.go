package config

import (
	"fmt"
	"path"
	"regexp"
	"sort"
	"strconv"
	"time"
)

// DefaultReleaseBranchPattern is the effective release.branchPattern when it
// is omitted from deploydeck.yaml. See Config.ReleaseBranchPattern.
const DefaultReleaseBranchPattern = "Release/*"

// releaseWindowDateLayout is the absolute-date form ParseReleaseWindow
// accepts (YYYY-MM-DD).
const releaseWindowDateLayout = "2006-01-02"

// releaseWindowPattern is the relative form ParseReleaseWindow accepts: a
// count followed by d (days), w (weeks) or m (calendar months).
var releaseWindowPattern = regexp.MustCompile(`^([0-9]+)([dwm])$`)

// ReleaseConfig configures the read-only release board (HU-021,
// `deploydeck release status`). Zero-value-safe like QuickDeployConfig and
// AIConfig: every field is optional and Load applies no defaulting entry for
// this section, so an entirely omitted `release:` block stays the zero value.
// The EFFECTIVE values are derived on demand by Config.ReleaseEnvironments,
// Config.ReleaseBranchPattern and Config.ReleaseCandidateRequires.
type ReleaseConfig struct {
	// Environments are the environment branches shown on the board, in
	// column order. Empty/omitted derives them from Branches (see
	// Config.ReleaseEnvironments).
	Environments []string `yaml:"environments"`
	// BranchPattern is the glob that recognizes release branches.
	// Empty/omitted means DefaultReleaseBranchPattern.
	BranchPattern string `yaml:"branchPattern"`
	// CandidateRequires lists the environment branches that make a story a
	// release candidate: being merged into ANY of them is enough.
	// Empty/omitted means [branches.uat].
	CandidateRequires []string `yaml:"candidateRequires"`
	// Window is how far back the board looks: Nd, Nw, Nm or a YYYY-MM-DD
	// date (see ParseReleaseWindow). Empty/omitted leaves the choice to the
	// command.
	Window string `yaml:"window"`
}

// ReleaseEnvironments returns the effective board environments in column
// order: release.environments when set, otherwise derived from Branches —
// branches.integration, then every other key except integration, uat and
// production sorted by key, then branches.uat — with empty values and
// duplicates dropped. It never mutates c; the result is a fresh slice (nil
// when there is nothing to show).
func (c Config) ReleaseEnvironments() []string {
	if len(c.Release.Environments) > 0 {
		return append([]string(nil), c.Release.Environments...)
	}

	others := make([]string, 0, len(c.Branches))
	for key := range c.Branches {
		if key != "integration" && key != "uat" && key != "production" {
			others = append(others, key)
		}
	}
	sort.Strings(others)

	keys := append(append([]string{"integration"}, others...), "uat")

	var environments []string
	seen := make(map[string]bool, len(keys))
	for _, key := range keys {
		branch := c.Branches[key]
		if branch == "" || seen[branch] {
			continue
		}
		seen[branch] = true
		environments = append(environments, branch)
	}
	return environments
}

// ReleaseBranchPattern returns the effective release-branch glob:
// release.branchPattern when set, otherwise DefaultReleaseBranchPattern.
func (c Config) ReleaseBranchPattern() string {
	if c.Release.BranchPattern != "" {
		return c.Release.BranchPattern
	}
	return DefaultReleaseBranchPattern
}

// ReleaseCandidateRequires returns the effective candidate branches:
// release.candidateRequires when set, otherwise [branches.uat], or nil when
// there is no uat branch either. It never mutates c.
func (c Config) ReleaseCandidateRequires() []string {
	if len(c.Release.CandidateRequires) > 0 {
		return append([]string(nil), c.Release.CandidateRequires...)
	}
	if uat := c.Branches["uat"]; uat != "" {
		return []string{uat}
	}
	return nil
}

// ParseReleaseWindow resolves a window value to the instant the window
// starts at. It accepts Nd, Nw or Nm with N >= 1 — that many days, weeks or
// calendar months before now — or a YYYY-MM-DD date, read as midnight in
// now's location. Anything else, including an empty string, is an error; the
// user-facing wording belongs to the caller (Validate for release.window,
// the command for --since).
func ParseReleaseWindow(value string, now time.Time) (time.Time, error) {
	if match := releaseWindowPattern.FindStringSubmatch(value); match != nil {
		count, err := strconv.Atoi(match[1])
		if err != nil || count < 1 {
			return time.Time{}, fmt.Errorf("invalid window %q: count must be >= 1", value)
		}
		switch match[2] {
		case "d":
			return now.AddDate(0, 0, -count), nil
		case "w":
			return now.AddDate(0, 0, -7*count), nil
		default:
			return now.AddDate(0, -count, 0), nil
		}
	}

	start, err := time.ParseInLocation(releaseWindowDateLayout, value, now.Location())
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid window %q", value)
	}
	return start, nil
}

// validateRelease applies the release section's rules. candidateRequires is
// checked against the EFFECTIVE environments, and only when it is explicitly
// set: the derived default is never a configuration error.
func validateRelease(c Config) error {
	for _, environment := range c.Release.Environments {
		if environment == "" {
			return fmt.Errorf("config: release.environments has an empty entry")
		}
	}

	if pattern := c.Release.BranchPattern; pattern != "" {
		if _, err := path.Match(pattern, "x"); err != nil {
			return fmt.Errorf("config: release.branchPattern %q is not a valid glob", pattern)
		}
	}

	if window := c.Release.Window; window != "" {
		if _, err := ParseReleaseWindow(window, time.Now()); err != nil {
			return fmt.Errorf("config: release.window %q is invalid (use Nd, Nw, Nm or YYYY-MM-DD)", window)
		}
	}

	if len(c.Release.CandidateRequires) > 0 {
		environments := c.ReleaseEnvironments()
		for _, required := range c.Release.CandidateRequires {
			if !containsString(environments, required) {
				return fmt.Errorf("config: release.candidateRequires entry %q is not in release.environments", required)
			}
		}
	}

	return nil
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
