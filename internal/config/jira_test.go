package config_test

import (
	"fmt"
	"testing"

	"github.com/malavolta/DeployDeck/internal/config"
)

const (
	jiraServerRequired = "config: jira.server is required when jira is configured"
	jiraServerFormat   = "config: jira.server %q must be an https URL with a host and no path, query or credentials"
	jiraProjectFormat  = "config: jira.project %q must look like a Jira project key (for example OTACUPYR)"
)

func TestConfig_Validate_Jira(t *testing.T) {
	tests := []struct {
		name    string
		jira    config.JiraConfig
		wantErr string // "" means valid
	}{
		{name: "valid server and project", jira: config.JiraConfig{Server: "https://giss.atlassian.net", Project: "OTACUPYR"}},
		{name: "server without project is valid", jira: config.JiraConfig{Server: "https://x.atlassian.net"}},
		{name: "server with trailing slash is valid", jira: config.JiraConfig{Server: "https://x.atlassian.net/"}},
		{name: "project with digits and underscore is valid", jira: config.JiraConfig{Server: "https://x.atlassian.net", Project: "AB_1"}},
		{name: "two character project is valid", jira: config.JiraConfig{Server: "https://x.atlassian.net", Project: "AB"}},

		{name: "project without server", jira: config.JiraConfig{Project: "OTACUPYR"}, wantErr: jiraServerRequired},

		{name: "http scheme", jira: config.JiraConfig{Server: "http://x.atlassian.net"}, wantErr: fmt.Sprintf(jiraServerFormat, "http://x.atlassian.net")},
		{name: "missing host", jira: config.JiraConfig{Server: "https://"}, wantErr: fmt.Sprintf(jiraServerFormat, "https://")},
		{name: "user info", jira: config.JiraConfig{Server: "https://user:pw@x.atlassian.net"}, wantErr: fmt.Sprintf(jiraServerFormat, "https://user:pw@x.atlassian.net")},
		{name: "path", jira: config.JiraConfig{Server: "https://x.atlassian.net/jira"}, wantErr: fmt.Sprintf(jiraServerFormat, "https://x.atlassian.net/jira")},
		{name: "query", jira: config.JiraConfig{Server: "https://x.atlassian.net?x=1"}, wantErr: fmt.Sprintf(jiraServerFormat, "https://x.atlassian.net?x=1")},
		{name: "fragment", jira: config.JiraConfig{Server: "https://x.atlassian.net#f"}, wantErr: fmt.Sprintf(jiraServerFormat, "https://x.atlassian.net#f")},
		{name: "no scheme", jira: config.JiraConfig{Server: "x.atlassian.net"}, wantErr: fmt.Sprintf(jiraServerFormat, "x.atlassian.net")},
		{name: "ftp scheme", jira: config.JiraConfig{Server: "ftp://x"}, wantErr: fmt.Sprintf(jiraServerFormat, "ftp://x")},
		{name: "unparsable", jira: config.JiraConfig{Server: "https://x.atlassian.net:notaport"}, wantErr: fmt.Sprintf(jiraServerFormat, "https://x.atlassian.net:notaport")},

		{name: "lower-case project", jira: config.JiraConfig{Server: "https://x.atlassian.net", Project: "otacupyr"}, wantErr: fmt.Sprintf(jiraProjectFormat, "otacupyr")},
		{name: "project with space", jira: config.JiraConfig{Server: "https://x.atlassian.net", Project: "OTA CUPYR"}, wantErr: fmt.Sprintf(jiraProjectFormat, "OTA CUPYR")},
		{name: "project starting with digit", jira: config.JiraConfig{Server: "https://x.atlassian.net", Project: "1ABC"}, wantErr: fmt.Sprintf(jiraProjectFormat, "1ABC")},
		{name: "single character project", jira: config.JiraConfig{Server: "https://x.atlassian.net", Project: "A"}, wantErr: fmt.Sprintf(jiraProjectFormat, "A")},
		{name: "project with trailing newline", jira: config.JiraConfig{Server: "https://x.atlassian.net", Project: "ABC\n"}, wantErr: fmt.Sprintf(jiraProjectFormat, "ABC\n")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.Jira = tt.jira

			err := cfg.Validate()

			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("Validate() = nil, want %q", tt.wantErr)
			}
			if err.Error() != tt.wantErr {
				t.Errorf("Validate() = %q, want %q", err.Error(), tt.wantErr)
			}
		})
	}
}

// Pre-existing behavior: a config that never mentions jira validates exactly
// as before the section existed.
func TestConfig_Validate_NoJiraSectionStillPasses(t *testing.T) {
	cfg := validConfig()

	if cfg.Jira != (config.JiraConfig{}) {
		t.Fatalf("validConfig().Jira = %+v, want zero value", cfg.Jira)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate() = %v, want nil", err)
	}
}

func TestLoad_JiraSection_StaysZeroWhenOmitted(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, dir, `
branches:
  integration: INT
`)

	cfg, err := config.Load(dir)
	if err != nil {
		t.Fatalf("Load() returned unexpected error: %v", err)
	}

	if cfg.Jira != (config.JiraConfig{}) {
		t.Errorf("Jira = %+v, want zero value", cfg.Jira)
	}
	if cfg.Jira.Configured() {
		t.Errorf("Jira.Configured() = true, want false")
	}
	if err := cfg.Validate(); err != nil {
		t.Errorf("Validate() = %v, want nil", err)
	}
}

func TestLoad_JiraSection_RoundTripsWhenExplicit(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, dir, `
jira:
  server: https://giss.atlassian.net
  project: OTACUPYR
`)

	cfg, err := config.Load(dir)
	if err != nil {
		t.Fatalf("Load() returned unexpected error: %v", err)
	}

	want := config.JiraConfig{Server: "https://giss.atlassian.net", Project: "OTACUPYR"}
	if cfg.Jira != want {
		t.Errorf("Jira = %+v, want %+v", cfg.Jira, want)
	}
	if err := cfg.Validate(); err != nil {
		t.Errorf("Validate() = %v, want nil", err)
	}
}

func TestJiraConfig_Configured(t *testing.T) {
	tests := []struct {
		name string
		jira config.JiraConfig
		want bool
	}{
		{name: "zero value", jira: config.JiraConfig{}, want: false},
		{name: "server only", jira: config.JiraConfig{Server: "https://x.atlassian.net"}, want: true},
		{name: "project only", jira: config.JiraConfig{Project: "ABC"}, want: true},
		{name: "both", jira: config.JiraConfig{Server: "https://x.atlassian.net", Project: "ABC"}, want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.jira.Configured(); got != tt.want {
				t.Errorf("Configured() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestJiraConfig_Host(t *testing.T) {
	tests := []struct {
		server string
		want   string
	}{
		{server: "https://giss.atlassian.net", want: "giss.atlassian.net"},
		{server: "https://GISS.Atlassian.NET/", want: "giss.atlassian.net"},
		{server: "https://jira.example.com:8443", want: "jira.example.com:8443"},
		{server: "", want: ""},
		{server: "x.atlassian.net", want: ""},
		{server: "https://x.atlassian.net:notaport", want: ""},
	}

	for _, tt := range tests {
		t.Run(tt.server, func(t *testing.T) {
			if got := (config.JiraConfig{Server: tt.server}).Host(); got != tt.want {
				t.Errorf("Host() = %q, want %q", got, tt.want)
			}
		})
	}
}

// JiraConfig.Validate is the section's own validator (S2), the one the
// `jira` commands call (S5b): same rules and texts as Config.Validate.
func TestJiraConfig_Validate(t *testing.T) {
	tests := []struct {
		name    string
		jira    config.JiraConfig
		wantErr string // "" means valid
	}{
		{name: "zero value (section omitted)", jira: config.JiraConfig{}},
		{name: "valid server and project", jira: config.JiraConfig{Server: "https://giss.atlassian.net", Project: "OTACUPYR"}},
		{name: "valid server with a port", jira: config.JiraConfig{Server: "https://127.0.0.1:8443"}},
		{name: "project without server", jira: config.JiraConfig{Project: "OTACUPYR"}, wantErr: jiraServerRequired},
		{name: "path and query", jira: config.JiraConfig{Server: "https://x.atlassian.net/evil/path?x=1"}, wantErr: fmt.Sprintf(jiraServerFormat, "https://x.atlassian.net/evil/path?x=1")},
		{name: "http scheme", jira: config.JiraConfig{Server: "http://x.atlassian.net"}, wantErr: fmt.Sprintf(jiraServerFormat, "http://x.atlassian.net")},
		{name: "user info", jira: config.JiraConfig{Server: "https://user:pw@x.atlassian.net"}, wantErr: fmt.Sprintf(jiraServerFormat, "https://user:pw@x.atlassian.net")},
		{name: "lower-case project", jira: config.JiraConfig{Server: "https://x.atlassian.net", Project: "otacupyr"}, wantErr: fmt.Sprintf(jiraProjectFormat, "otacupyr")},
		{name: "dot-dot project", jira: config.JiraConfig{Server: "https://x.atlassian.net", Project: ".."}, wantErr: fmt.Sprintf(jiraProjectFormat, "..")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.jira.Validate()

			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}
				return
			}
			if err == nil || err.Error() != tt.wantErr {
				t.Fatalf("Validate() = %v, want %q", err, tt.wantErr)
			}

			// Config.Validate reports the section's error unchanged.
			cfg := validConfig()
			cfg.Jira = tt.jira
			if got := cfg.Validate(); got == nil || got.Error() != tt.wantErr {
				t.Errorf("Config.Validate() = %v, want %q", got, tt.wantErr)
			}
		})
	}
}
