package prereq

import (
	"context"
	"errors"
	"fmt"

	"github.com/malavolta/DeployDeck/internal/jira"
)

// nameJira is the PrereqCheck.Name of the Jira check.
const nameJira = "Jira"

// JiraSession is what CheckJira asks of Jira once credentials are in hand:
// whose they are and whether the configured project is visible to them.
// *jira.Client satisfies it; tests use a fake.
type JiraSession interface {
	Myself(ctx context.Context) (jira.User, error)
	ProjectVisible(ctx context.Context, key string) (bool, error)
}

// CheckJira reports whether Jira accepts DeployDeck's credentials as an
// informative, NON-BLOCKING PrereqCheck (jira-auth, HU-022) with the same
// contract as CheckAI: it never uses StatusBlocking, and it is skipped (OK)
// when `jira:` is not configured or no connector was injected.
//
// Identity is always checked first; the project, when one is configured, is
// only asked for once Jira has accepted the credentials. The detail names
// where the credentials came from (environment or keyring) and never
// carries the token: it is built from fixed texts, the source, the
// configured project key and errors of internal/jira, which are token-free.
func (c *Checker) CheckJira(ctx context.Context) (PrereqCheck, error) {
	cfg := c.Config.Jira
	if cfg.Server == "" {
		return jiraResult(StatusOK, "Jira check skipped (jira is not configured)"), nil
	}
	if c.Jira == nil {
		return jiraResult(StatusOK, "Jira check skipped (no Jira client configured)"), nil
	}

	// A connector error means the credentials could not be resolved (a
	// half-set or host-mismatched environment, an unreadable stored entry):
	// nothing was sent, so it is not reported as an unreachable Jira.
	session, source, err := c.Jira(cfg)
	if err != nil {
		return jiraResult(StatusWarning, fmt.Sprintf("Jira credentials problem: %v", err)), nil
	}
	if session == nil {
		return jiraResult(StatusWarning, "no Jira credentials; run: deploydeck jira login"), nil
	}

	if _, err := session.Myself(ctx); err != nil {
		if errors.Is(err, jira.ErrUnauthorized) {
			return jiraResult(StatusWarning, fmt.Sprintf("Jira rejected the credentials (%s); run: deploydeck jira login", source)), nil
		}
		return jiraUnreachable(err), nil
	}

	if cfg.Project == "" {
		return jiraResult(StatusOK, fmt.Sprintf("authenticated (%s)", source)), nil
	}

	visible, err := session.ProjectVisible(ctx, cfg.Project)
	if err != nil {
		return jiraUnreachable(err), nil
	}
	if !visible {
		return jiraResult(StatusWarning, fmt.Sprintf("authenticated (%s), but project %s is not visible", source, cfg.Project)), nil
	}
	return jiraResult(StatusOK, fmt.Sprintf("authenticated (%s), project %s visible", source, cfg.Project)), nil
}

func jiraResult(status Status, detail string) PrereqCheck {
	return PrereqCheck{Name: nameJira, Status: status, Detail: detail}
}

func jiraUnreachable(err error) PrereqCheck {
	return jiraResult(StatusWarning, fmt.Sprintf("could not reach Jira: %v", err))
}
