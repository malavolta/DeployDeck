package config

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// JiraConfig points DeployDeck at a Jira Cloud site (jira-auth, HU-022).
// Zero-value-safe like AIConfig: an entirely omitted `jira:` block is valid
// and means "Jira is not configured", so Load applies no defaulting entry
// for this section.
//
// Credentials NEVER live here: the e-mail and the API token are read from
// the environment or the operating system's credential store (see
// internal/jira and internal/secret), never from deploydeck.yaml.
type JiraConfig struct {
	// Server is the site root, e.g. "https://acme.atlassian.net": https
	// only, with a host and no path, query, fragment or user info. Required
	// once the section is present.
	Server string `yaml:"server"`
	// Project is an optional Jira project key (e.g. "PROYECTO").
	Project string `yaml:"project"`
}

// jiraProjectKeyPattern is the shape of a Jira project key. Go's `$`
// (without the m flag) matches only at the very end of the text, so a
// trailing newline does not slip through.
var jiraProjectKeyPattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]+$`)

// Configured reports whether any JiraConfig field was set, so Validate
// applies its rules only once the user has opted into the section.
func (j JiraConfig) Configured() bool {
	return j.Server != "" || j.Project != ""
}

// Host returns the lower-cased host (including a port, when one is given)
// of Server, or "" when Server does not parse as a URL with a host. It is
// the account name of the server's credential-store entry.
func (j JiraConfig) Host() string {
	parsed, err := url.Parse(j.Server)
	if err != nil {
		return ""
	}
	return strings.ToLower(parsed.Host)
}

// Validate enforces the jira section's rules, only when it is present (an
// omitted section is valid). Config.Validate calls it, and so do the `jira`
// commands right after loading the config, which does not validate by
// itself.
func (j JiraConfig) Validate() error {
	if !j.Configured() {
		return nil
	}

	if j.Server == "" {
		return fmt.Errorf("config: jira.server is required when jira is configured")
	}
	if !isBareHTTPSURL(j.Server) {
		return fmt.Errorf("config: jira.server %q must be an https URL with a host and no path, query or credentials", j.Server)
	}

	if j.Project != "" && !jiraProjectKeyPattern.MatchString(j.Project) {
		return fmt.Errorf("config: jira.project %q must look like a Jira project key (for example PROYECTO)", j.Project)
	}

	return nil
}

// isBareHTTPSURL reports whether server is exactly an https scheme plus a
// host (optionally with a port and a lone trailing "/"): no user info, no
// path, no query and no fragment.
func isBareHTTPSURL(server string) bool {
	parsed, err := url.Parse(server)
	if err != nil {
		return false
	}
	if parsed.Scheme != "https" || parsed.Opaque != "" || parsed.Hostname() == "" {
		return false
	}
	if parsed.User != nil {
		return false
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return false
	}
	// strings.ContainsAny also catches an EMPTY query or fragment ("…?",
	// "…#"), which url.Parse reports only through ForceQuery or not at all.
	if parsed.RawQuery != "" || parsed.Fragment != "" || strings.ContainsAny(server, "?#") {
		return false
	}
	return true
}
