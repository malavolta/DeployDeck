package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCodeAnalyzer_DefaultsOnLoad(t *testing.T) {
	dir := t.TempDir()
	yaml := `
branches:
  integration: INT
sandboxes:
  INT:
    alias: INT_SBX
    testLevel: RunLocalTests
ticketPatterns:
  - "PROJ-?[0-9]+"
`
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.CodeAnalyzer.IsEnabled() {
		t.Error("expected codeAnalyzer.enabled to default to true")
	}
	if !cfg.CodeAnalyzer.ShouldFailOnIncrease() {
		t.Error("expected codeAnalyzer.failOnIncrease to default to true")
	}
	if cfg.CodeAnalyzer.EffectiveConfigFile() != DefaultCodeAnalyzerConfigFile {
		t.Errorf("configFile = %q, want %q", cfg.CodeAnalyzer.EffectiveConfigFile(), DefaultCodeAnalyzerConfigFile)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestCodeAnalyzer_BareLiteralDisabled(t *testing.T) {
	var cfg Config
	if cfg.CodeAnalyzer.IsEnabled() {
		t.Error("bare Config{} literal must not enable codeAnalyzer")
	}
	if !cfg.CodeAnalyzer.ShouldFailOnIncrease() {
		t.Error("bare Config{} ShouldFailOnIncrease must default to true")
	}
	if cfg.CodeAnalyzer.EffectiveConfigFile() != DefaultCodeAnalyzerConfigFile {
		t.Errorf("EffectiveConfigFile = %q, want %q", cfg.CodeAnalyzer.EffectiveConfigFile(), DefaultCodeAnalyzerConfigFile)
	}
}

func TestCodeAnalyzer_ExplicitOverrides(t *testing.T) {
	dir := t.TempDir()
	yaml := `
branches:
  integration: INT
sandboxes:
  INT:
    alias: INT_SBX
    testLevel: RunLocalTests
codeAnalyzer:
  enabled: false
  configFile: custom/ca.yml
  ruleSelector: eslint
  maxSeverity: 3
  failOnIncrease: false
automation:
  stops:
    - codeAnalyzer
`
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.CodeAnalyzer.IsEnabled() {
		t.Error("expected enabled=false")
	}
	if cfg.CodeAnalyzer.ShouldFailOnIncrease() {
		t.Error("expected failOnIncrease=false")
	}
	if cfg.CodeAnalyzer.ConfigFile != "custom/ca.yml" {
		t.Errorf("configFile = %q, want custom/ca.yml", cfg.CodeAnalyzer.ConfigFile)
	}
	if cfg.CodeAnalyzer.RuleSelector != "eslint" {
		t.Errorf("ruleSelector = %q, want eslint", cfg.CodeAnalyzer.RuleSelector)
	}
	if cfg.CodeAnalyzer.MaxSeverity == nil || *cfg.CodeAnalyzer.MaxSeverity != 3 {
		t.Errorf("maxSeverity = %v, want 3", cfg.CodeAnalyzer.MaxSeverity)
	}
	if !cfg.AutomationFor("INT").StopsAt(CheckpointCodeAnalyzer) {
		t.Error("expected automation.stops to include codeAnalyzer")
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestCodeAnalyzer_Validate(t *testing.T) {
	base := func() Config {
		return Config{
			PollIntervalSeconds: DefaultPollIntervalSeconds,
			PollTimeoutSeconds:  DefaultPollTimeoutSeconds,
		}
	}

	t.Run("maxSeverity bounds", func(t *testing.T) {
		for _, ok := range []int{1, 3, 5} {
			c := base()
			v := ok
			c.CodeAnalyzer.MaxSeverity = &v
			if err := c.Validate(); err != nil {
				t.Errorf("maxSeverity=%d unexpectedly rejected: %v", ok, err)
			}
		}
		for _, bad := range []int{0, -1, 6} {
			c := base()
			v := bad
			c.CodeAnalyzer.MaxSeverity = &v
			err := c.Validate()
			if err == nil || !strings.Contains(err.Error(), "maxSeverity") {
				t.Errorf("maxSeverity=%d: expected maxSeverity error, got %v", bad, err)
			}
		}
	})

	t.Run("configFile rejects absolute and parent traversal", func(t *testing.T) {
		for _, bad := range []string{"/etc/ca.yml", "../ca.yml", "dir/../ca.yml"} {
			c := base()
			c.CodeAnalyzer.ConfigFile = bad
			err := c.Validate()
			if err == nil || !strings.Contains(err.Error(), "configFile") {
				t.Errorf("configFile=%q: expected configFile error, got %v", bad, err)
			}
		}
	})
}
