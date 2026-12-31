package config

import (
	"fmt"
	"path/filepath"
	"strings"
)

// DefaultCodeAnalyzerConfigFile is applied when codeAnalyzer.configFile is
// omitted from deploydeck.yaml loaded via Load.
const DefaultCodeAnalyzerConfigFile = "code-analyzer.yml"

// CodeAnalyzerConfig configures differential Salesforce Code Analyzer
// (`sf code-analyzer run`) validation between PackageReview and QueueReview.
//
// Enabled and FailOnIncrease are *bool so Load can default both to true when
// omitted while keeping a bare Config{} literal (used by tests that do not
// call Load) disabled by default.
type CodeAnalyzerConfig struct {
	// Enabled toggles the Code Analyzer prerequisite check and promotion
	// step. Load defaults an omitted value to true.
	Enabled *bool `yaml:"enabled"`
	// ConfigFile is the path to the Code Analyzer YAML config, relative to
	// ProjectDir (or absolute). Load defaults an omitted value to
	// DefaultCodeAnalyzerConfigFile ("code-analyzer.yml").
	ConfigFile string `yaml:"configFile"`
	// RuleSelector is an optional `--rule-selector` value (e.g.
	// "Recommended" or "eslint").
	RuleSelector string `yaml:"ruleSelector"`
	// MaxSeverity is an optional upper bound on violation severity (1 =
	// Critical .. 5 = Info). When set, violations with severity > MaxSeverity
	// are ignored during diffing.
	MaxSeverity *int `yaml:"maxSeverity"`
	// FailOnIncrease blocks advancing when any (file, engine, rule) count
	// increases relative to the target branch. Load defaults an omitted
	// value to true.
	FailOnIncrease *bool `yaml:"failOnIncrease"`
}

// IsEnabled reports whether Code Analyzer is active. A nil Enabled (bare
// Config{} literal) resolves to false; Load defaults omitted Enabled to true.
func (c CodeAnalyzerConfig) IsEnabled() bool {
	return c.Enabled != nil && *c.Enabled
}

// ShouldFailOnIncrease reports whether an increase in violations blocks
// advancing. A nil FailOnIncrease resolves to true.
func (c CodeAnalyzerConfig) ShouldFailOnIncrease() bool {
	return c.FailOnIncrease == nil || *c.FailOnIncrease
}

// EffectiveConfigFile returns ConfigFile when set, or
// DefaultCodeAnalyzerConfigFile otherwise.
func (c CodeAnalyzerConfig) EffectiveConfigFile() string {
	if c.ConfigFile != "" {
		return c.ConfigFile
	}
	return DefaultCodeAnalyzerConfigFile
}

func boolPtr(v bool) *bool { return &v }

func validateCodeAnalyzer(c Config) error {
	ca := c.CodeAnalyzer
	if ca.MaxSeverity != nil && (*ca.MaxSeverity < 1 || *ca.MaxSeverity > 5) {
		return fmt.Errorf("config: codeAnalyzer.maxSeverity must be between 1 and 5, got %d", *ca.MaxSeverity)
	}
	if ca.ConfigFile != "" {
		if filepath.IsAbs(ca.ConfigFile) {
			return fmt.Errorf("config: codeAnalyzer.configFile %q must be relative to projectDir", ca.ConfigFile)
		}
		for _, seg := range strings.Split(filepath.ToSlash(ca.ConfigFile), "/") {
			if seg == ".." {
				return fmt.Errorf("config: codeAnalyzer.configFile %q must not contain \"..\"", ca.ConfigFile)
			}
		}
	}
	return nil
}
