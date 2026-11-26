package prereq_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/malavolta/DeployDeck/internal/config"
	"github.com/malavolta/DeployDeck/internal/exec"
	"github.com/malavolta/DeployDeck/internal/git"
	"github.com/malavolta/DeployDeck/internal/jira"
	"github.com/malavolta/DeployDeck/internal/prereq"
	"github.com/malavolta/DeployDeck/internal/salesforce"
)

// fakeJiraToken is what the fake connectors "hold"; no detail may show it.
const fakeJiraToken = "fake-token-that-must-never-be-rendered"

// fakeJiraSession is a canned prereq.JiraSession.
type fakeJiraSession struct {
	myselfErr  error
	visible    bool
	projectErr error

	projectKeys []string
}

func (f *fakeJiraSession) Myself(context.Context) (jira.User, error) {
	if f.myselfErr != nil {
		return jira.User{}, f.myselfErr
	}
	return jira.User{AccountID: "abc", DisplayName: "Nombre Apellido"}, nil
}

func (f *fakeJiraSession) ProjectVisible(_ context.Context, key string) (bool, error) {
	f.projectKeys = append(f.projectKeys, key)
	return f.visible, f.projectErr
}

// connectWith returns a Checker.Jira that hands out session with source.
func connectWith(session prereq.JiraSession, source jira.Source) func(config.JiraConfig) (prereq.JiraSession, jira.Source, error) {
	return func(config.JiraConfig) (prereq.JiraSession, jira.Source, error) {
		return session, source, nil
	}
}

func jiraConfig(project string) config.Config {
	return config.Config{Jira: config.JiraConfig{Server: "https://example.atlassian.net", Project: project}}
}

func TestChecker_CheckJira_Outcomes(t *testing.T) {
	tests := []struct {
		name       string
		cfg        config.Config
		connect    func(config.JiraConfig) (prereq.JiraSession, jira.Source, error)
		wantStatus prereq.Status
		wantDetail string
	}{
		{
			name: "not configured is skipped without resolving credentials",
			cfg:  config.Config{},
			connect: func(config.JiraConfig) (prereq.JiraSession, jira.Source, error) {
				panic("the connector must not be called when jira is not configured")
			},
			wantStatus: prereq.StatusOK,
			wantDetail: "Jira check skipped (jira is not configured)",
		},
		{
			name:       "not configured with no connector",
			cfg:        config.Config{},
			connect:    nil,
			wantStatus: prereq.StatusOK,
			wantDetail: "Jira check skipped (jira is not configured)",
		},
		{
			name:       "configured but no connector injected",
			cfg:        jiraConfig("PROYECTO"),
			connect:    nil,
			wantStatus: prereq.StatusOK,
			wantDetail: "Jira check skipped (no Jira client configured)",
		},
		{
			name: "no credentials",
			cfg:  jiraConfig("PROYECTO"),
			connect: func(config.JiraConfig) (prereq.JiraSession, jira.Source, error) {
				return nil, jira.SourceNone, nil
			},
			wantStatus: prereq.StatusWarning,
			wantDetail: "no Jira credentials; run: deploydeck jira login",
		},
		{
			name:       "rejected, from the keyring",
			cfg:        jiraConfig("PROYECTO"),
			connect:    connectWith(&fakeJiraSession{myselfErr: jira.ErrUnauthorized}, jira.SourceKeyring),
			wantStatus: prereq.StatusWarning,
			wantDetail: "Jira rejected the credentials (keyring); run: deploydeck jira login",
		},
		{
			name:       "rejected, from the environment",
			cfg:        jiraConfig(""),
			connect:    connectWith(&fakeJiraSession{myselfErr: jira.ErrUnauthorized}, jira.SourceEnvironment),
			wantStatus: prereq.StatusWarning,
			wantDetail: "Jira rejected the credentials (environment); run: deploydeck jira login",
		},
		{
			name:       "project not visible",
			cfg:        jiraConfig("PROYECTO"),
			connect:    connectWith(&fakeJiraSession{visible: false}, jira.SourceKeyring),
			wantStatus: prereq.StatusWarning,
			wantDetail: "authenticated (keyring), but project PROYECTO is not visible",
		},
		{
			name:       "unreachable",
			cfg:        jiraConfig("PROYECTO"),
			connect:    connectWith(&fakeJiraSession{myselfErr: errors.New("jira: requesting /rest/api/3/myself: dial tcp: connection refused")}, jira.SourceKeyring),
			wantStatus: prereq.StatusWarning,
			wantDetail: "could not reach Jira: jira: requesting /rest/api/3/myself: dial tcp: connection refused",
		},
		{
			name:       "project request fails",
			cfg:        jiraConfig("PROYECTO"),
			connect:    connectWith(&fakeJiraSession{projectErr: errors.New("jira: unexpected status 500 from /rest/api/3/project/PROYECTO")}, jira.SourceEnvironment),
			wantStatus: prereq.StatusWarning,
			wantDetail: "could not reach Jira: jira: unexpected status 500 from /rest/api/3/project/PROYECTO",
		},
		{
			name: "credentials cannot be resolved",
			cfg:  jiraConfig("PROYECTO"),
			connect: func(config.JiraConfig) (prereq.JiraSession, jira.Source, error) {
				return nil, jira.SourceNone, errors.New("jira: set DEPLOYDECK_JIRA_HOST, DEPLOYDECK_JIRA_EMAIL and DEPLOYDECK_JIRA_TOKEN together, or none")
			},
			wantStatus: prereq.StatusWarning,
			wantDetail: "Jira credentials problem: jira: set DEPLOYDECK_JIRA_HOST, DEPLOYDECK_JIRA_EMAIL and DEPLOYDECK_JIRA_TOKEN together, or none",
		},
		{
			name: "credentials bound to another host",
			cfg:  jiraConfig("PROYECTO"),
			connect: func(config.JiraConfig) (prereq.JiraSession, jira.Source, error) {
				return nil, jira.SourceNone, errors.New(`jira: DEPLOYDECK_JIRA_HOST is "acme.atlassian.net" but jira.server is "example.atlassian.net"; refusing to send the credentials`)
			},
			wantStatus: prereq.StatusWarning,
			wantDetail: `Jira credentials problem: jira: DEPLOYDECK_JIRA_HOST is "acme.atlassian.net" but jira.server is "example.atlassian.net"; refusing to send the credentials`,
		},
		{
			name: "stored credentials unreadable",
			cfg:  jiraConfig("PROYECTO"),
			connect: func(config.JiraConfig) (prereq.JiraSession, jira.Source, error) {
				return nil, jira.SourceNone, errors.New("jira: stored credentials for example.atlassian.net are unreadable; run: deploydeck jira login")
			},
			wantStatus: prereq.StatusWarning,
			wantDetail: "Jira credentials problem: jira: stored credentials for example.atlassian.net are unreadable; run: deploydeck jira login",
		},
		{
			name:       "ok without a project",
			cfg:        jiraConfig(""),
			connect:    connectWith(&fakeJiraSession{}, jira.SourceEnvironment),
			wantStatus: prereq.StatusOK,
			wantDetail: "authenticated (environment)",
		},
		{
			name:       "ok with a visible project",
			cfg:        jiraConfig("PROYECTO"),
			connect:    connectWith(&fakeJiraSession{visible: true}, jira.SourceKeyring),
			wantStatus: prereq.StatusOK,
			wantDetail: "authenticated (keyring), project PROYECTO visible",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			checker := &prereq.Checker{Config: tt.cfg, Jira: tt.connect}

			check, err := checker.CheckJira(context.Background())
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if check.Name != "Jira" {
				t.Errorf("Name = %q, want %q", check.Name, "Jira")
			}
			if check.Status != tt.wantStatus {
				t.Errorf("Status = %q, want %q", check.Status, tt.wantStatus)
			}
			if check.Detail != tt.wantDetail {
				t.Errorf("Detail mismatch\n got: %s\nwant: %s", check.Detail, tt.wantDetail)
			}
			// The table above covers every outcome: none may block.
			if check.Status == prereq.StatusBlocking {
				t.Errorf("the Jira check must never block, got %+v", check)
			}
			if strings.Contains(check.Detail+check.FixCommand, fakeJiraToken) {
				t.Errorf("the check renders the token: %+v", check)
			}
		})
	}
}

// TestChecker_CheckJira_ChecksIdentityBeforeProject proves a rejected
// identity never reaches the project request, and that the project asked
// for is the configured key.
func TestChecker_CheckJira_ChecksIdentityBeforeProject(t *testing.T) {
	rejected := &fakeJiraSession{myselfErr: jira.ErrUnauthorized, visible: true}
	checker := &prereq.Checker{Config: jiraConfig("PROYECTO"), Jira: connectWith(rejected, jira.SourceKeyring)}
	if _, err := checker.CheckJira(context.Background()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(rejected.projectKeys) != 0 {
		t.Fatalf("no project request is expected after a rejected identity, got %v", rejected.projectKeys)
	}

	accepted := &fakeJiraSession{visible: true}
	checker.Jira = connectWith(accepted, jira.SourceKeyring)
	if _, err := checker.CheckJira(context.Background()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(accepted.projectKeys) != 1 || accepted.projectKeys[0] != "PROYECTO" {
		t.Fatalf("project requests = %v, want [PROYECTO]", accepted.projectKeys)
	}
}

// TestChecker_CheckJira_ConnectorSeesTheConfiguredSection proves the
// connector receives the jira section as configured.
func TestChecker_CheckJira_ConnectorSeesTheConfiguredSection(t *testing.T) {
	var got config.JiraConfig
	checker := &prereq.Checker{
		Config: jiraConfig("PROYECTO"),
		Jira: func(jc config.JiraConfig) (prereq.JiraSession, jira.Source, error) {
			got = jc
			return nil, jira.SourceNone, nil
		},
	}

	if _, err := checker.CheckJira(context.Background()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !reflect.DeepEqual(got, jiraConfig("PROYECTO").Jira) {
		t.Fatalf("connector received %+v", got)
	}
}

// TestChecker_Check_IncludesJiraCheck_NeverBlocking proves Check() reports
// the Jira check (between the AI check and the lock) and that a failing
// Jira never turns the report blocking on its own.
func TestChecker_Check_IncludesJiraCheck_NeverBlocking(t *testing.T) {
	gitRunner := exec.NewFakeRunner() // every git call "fails to start"; only the Jira check is asserted

	sfRunner := exec.NewFakeRunner()
	sfRunner.When("sf", []string{"--version"}, exec.CommandResult{ExitCode: 0, Stdout: []byte("@salesforce/cli/2.63.6 darwin-arm64 node-v22.11.0\n")})
	sfRunner.When("sf", []string{"plugins", "--json"}, exec.CommandResult{ExitCode: 0, Stdout: []byte(`[{"name":"sfdx-git-delta","version":"5.35.0","children":[]}]`)})
	sfRunner.When("sf", []string{"org", "list", "--json"}, exec.CommandResult{ExitCode: 0, Stdout: []byte(`{"status":0,"result":{}}`)})

	newChecker := func() *prereq.Checker {
		return &prereq.Checker{
			GitRoot:       "/repo",
			ArtifactsRoot: "/repo",
			Git:           git.New(gitRunner),
			SF:            salesforce.New(sfRunner),
		}
	}

	find := func(checks []prereq.PrereqCheck, name string) int {
		for i := range checks {
			if checks[i].Name == name {
				return i
			}
		}
		return -1
	}

	// Jira nil and not configured: every pre-jira-auth Checker.
	checks, err := newChecker().Check(context.Background())
	if err != nil {
		t.Fatalf("Check() with nil Jira must not error: %v", err)
	}
	at := find(checks, "Jira")
	if at < 0 {
		t.Fatal("expected Check() to include the Jira check even when it is skipped")
	}
	if checks[at].Status != prereq.StatusOK {
		t.Fatalf("expected the skipped Jira check to be OK, got %+v", checks[at])
	}
	if ai := find(checks, "AI model"); ai < 0 || at != ai+1 {
		t.Fatalf("the Jira check must come right after the AI check (AI at %d, Jira at %d)", ai, at)
	}

	// Jira configured and rejecting: reported as a warning, never blocking.
	failing := newChecker()
	failing.Config.Jira = jiraConfig("PROYECTO").Jira
	failing.Jira = connectWith(&fakeJiraSession{myselfErr: jira.ErrUnauthorized}, jira.SourceKeyring)
	checks, err = failing.Check(context.Background())
	if err != nil {
		t.Fatalf("Check() must not error when Jira rejects the credentials: %v", err)
	}
	at = find(checks, "Jira")
	if at < 0 || checks[at].Status != prereq.StatusWarning {
		t.Fatalf("expected a Jira warning, got index %d in %+v", at, checks)
	}
}
