package config

import (
	"fmt"
	"path"
	"sort"
	"strings"
)

// Automation modes and PR title sources accepted in deploydeck.yaml.
const (
	AutomationModeAuto   = "auto"
	AutomationModeManual = "manual"

	AutomationPRTitleFormula = "formula"
	AutomationPRTitleAI      = "ai"
)

// Checkpoints the automatic flow can be told to always stop at
// (automation.stops). The plan preview is not listed: it always stops, since
// confirming it is the consent for everything that follows.
const (
	CheckpointVerification = "verification"
	CheckpointPackage      = "package"
	CheckpointCodeAnalyzer = "codeAnalyzer"
	CheckpointProfileGuard = "profileGuard"
	CheckpointQueue        = "queue"
	CheckpointPush         = "push"
	CheckpointPR           = "pr"
)

// AutomationCheckpoints lists every valid automation.stops entry, in flow
// order.
var AutomationCheckpoints = []string{
	CheckpointVerification,
	CheckpointPackage,
	CheckpointCodeAnalyzer,
	CheckpointProfileGuard,
	CheckpointQueue,
	CheckpointPush,
	CheckpointPR,
}

// AutomationConfig is the optional `automation` section: whether the
// promotion flow advances on its own after the plan is confirmed.
//
// Load defaults an omitted Mode to auto and an omitted PRTitle to formula. A
// bare Config{} literal is never defaulted, so its empty Mode resolves to
// manual (see AutomationFor): code that builds a config by hand keeps the
// step-by-step flow.
type AutomationConfig struct {
	// Mode is auto or manual.
	Mode string `yaml:"mode"`
	// PRTitle is formula (the formula title) or ai (wait for the local
	// model's suggestion and use it, falling back to the formula title).
	PRTitle string `yaml:"prTitle"`
	// Stops names checkpoints that always wait for the user, even in auto.
	Stops []string `yaml:"stops"`
	// Environments overrides Mode per target branch or glob (e.g.
	// "Release/*"), keyed like Sandboxes and Gates.
	Environments map[string]AutomationEnvConfig `yaml:"environments"`
}

// AutomationEnvConfig is one per-target override. An empty Mode inherits the
// top-level one.
type AutomationEnvConfig struct {
	Mode string `yaml:"mode"`
}

// Automation is the effective automation policy for one target.
type Automation struct {
	// Auto reports whether the flow advances on its own for this target.
	Auto bool
	// AITitle reports whether the PR title comes from the AI suggestion.
	AITitle bool

	stops []string
}

// StopsAt reports whether checkpoint was configured to always wait for the
// user.
func (a Automation) StopsAt(checkpoint string) bool {
	for _, stop := range a.stops {
		if stop == checkpoint {
			return true
		}
	}
	return false
}

// AutomationFor resolves the automation policy for target: an exact
// Environments key first, then a glob (patterns tried in sorted order, so two
// matching globs resolve the same way every time), then the top-level mode.
// An entry with an empty mode inherits the top-level one.
func (c Config) AutomationFor(target string) Automation {
	return Automation{
		Auto:    c.automationMode(target) == AutomationModeAuto,
		AITitle: c.Automation.PRTitle == AutomationPRTitleAI,
		stops:   c.Automation.Stops,
	}
}

func (c Config) automationMode(target string) string {
	if env, ok := c.Automation.Environments[target]; ok {
		if env.Mode != "" {
			return env.Mode
		}
		return c.Automation.Mode
	}

	for _, pattern := range sortedAutomationEnvironments(c.Automation) {
		matched, err := path.Match(pattern, target)
		if err != nil || !matched {
			continue
		}
		if mode := c.Automation.Environments[pattern].Mode; mode != "" {
			return mode
		}
		break
	}

	return c.Automation.Mode
}

func sortedAutomationEnvironments(a AutomationConfig) []string {
	keys := make([]string, 0, len(a.Environments))
	for key := range a.Environments {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// validateAutomation rejects unknown modes, title sources and checkpoints,
// and an ai title without the ai section enabled. Empty values are valid:
// they mean "not set".
func validateAutomation(c Config) error {
	a := c.Automation

	if !validAutomationMode(a.Mode) {
		return fmt.Errorf("config: automation.mode %q must be auto or manual", a.Mode)
	}

	switch a.PRTitle {
	case "", AutomationPRTitleFormula, AutomationPRTitleAI:
	default:
		return fmt.Errorf("config: automation.prTitle %q must be formula or ai", a.PRTitle)
	}

	for _, stop := range a.Stops {
		if !isAutomationCheckpoint(stop) {
			return fmt.Errorf(
				"config: automation.stops entry %q is not a checkpoint (allowed: %s)",
				stop, strings.Join(AutomationCheckpoints, ", "),
			)
		}
	}

	for _, target := range sortedAutomationEnvironments(a) {
		if mode := a.Environments[target].Mode; !validAutomationMode(mode) {
			return fmt.Errorf("config: automation.environments %q has mode %q, must be auto or manual", target, mode)
		}
	}

	if a.PRTitle == AutomationPRTitleAI && !c.AI.Enabled {
		return fmt.Errorf("config: automation.prTitle is ai but ai is not enabled")
	}

	return nil
}

func validAutomationMode(mode string) bool {
	return mode == "" || mode == AutomationModeAuto || mode == AutomationModeManual
}

func isAutomationCheckpoint(name string) bool {
	for _, checkpoint := range AutomationCheckpoints {
		if name == checkpoint {
			return true
		}
	}
	return false
}
