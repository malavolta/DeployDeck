package config_test

import (
	"testing"

	"github.com/malavolta/DeployDeck/internal/config"
)

func TestLoad_AutomationDefaultsToAutoWithFormulaTitle(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, dir, "branches:\n  integration: INT\n")

	cfg, err := config.Load(dir)
	if err != nil {
		t.Fatalf("Load() returned unexpected error: %v", err)
	}

	if cfg.Automation.Mode != "auto" {
		t.Errorf("Automation.Mode = %q, want %q", cfg.Automation.Mode, "auto")
	}
	if cfg.Automation.PRTitle != "formula" {
		t.Errorf("Automation.PRTitle = %q, want %q", cfg.Automation.PRTitle, "formula")
	}
	got := cfg.AutomationFor("INT")
	if !got.Auto || got.AITitle {
		t.Errorf("AutomationFor(INT) = %+v, want Auto=true AITitle=false", got)
	}
	if err := cfg.Validate(); err != nil {
		t.Errorf("Validate() on a config without an automation section = %v, want nil", err)
	}
}

func TestLoad_AutomationParsesConfiguredSection(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, dir, `
automation:
  mode: manual
  prTitle: ai
  stops: [queue, pr]
  environments:
    "Release/*":
      mode: auto
`)

	cfg, err := config.Load(dir)
	if err != nil {
		t.Fatalf("Load() returned unexpected error: %v", err)
	}

	if cfg.Automation.Mode != "manual" || cfg.Automation.PRTitle != "ai" {
		t.Errorf("Automation = %+v, want mode manual and prTitle ai", cfg.Automation)
	}
	if got := cfg.Automation.Stops; len(got) != 2 || got[0] != "queue" || got[1] != "pr" {
		t.Errorf("Automation.Stops = %v, want [queue pr]", got)
	}
	if got := cfg.Automation.Environments["Release/*"].Mode; got != "auto" {
		t.Errorf("Environments[Release/*].Mode = %q, want %q", got, "auto")
	}
}

func TestConfig_AutomationFor_BareLiteralIsManual(t *testing.T) {
	got := config.Config{}.AutomationFor("INT")
	if got.Auto {
		t.Errorf("AutomationFor on a bare Config{} = %+v, want Auto=false", got)
	}
}

func TestConfig_AutomationFor_ResolvesExactThenGlobThenTopLevel(t *testing.T) {
	cfg := config.Config{
		Automation: config.AutomationConfig{
			Mode:    "auto",
			PRTitle: "ai",
			Stops:   []string{"queue"},
			Environments: map[string]config.AutomationEnvConfig{
				"Release/1.0": {Mode: "auto"},
				"Release/*":   {Mode: "manual"},
				"UAT":         {},
			},
		},
	}

	tests := []struct {
		target   string
		wantAuto bool
	}{
		{"Release/1.0", true},
		{"Release/2.0", false},
		{"INT", true},
		{"UAT", true},
	}
	for _, tt := range tests {
		got := cfg.AutomationFor(tt.target)
		if got.Auto != tt.wantAuto {
			t.Errorf("AutomationFor(%q).Auto = %v, want %v", tt.target, got.Auto, tt.wantAuto)
		}
		if !got.AITitle {
			t.Errorf("AutomationFor(%q).AITitle = false, want true", tt.target)
		}
		if !got.StopsAt("queue") || got.StopsAt("pr") {
			t.Errorf("AutomationFor(%q) stops: queue=%v pr=%v, want true/false",
				tt.target, got.StopsAt("queue"), got.StopsAt("pr"))
		}
	}
}

func TestConfig_Validate_Automation(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*config.Config)
		wantErr string
	}{
		{
			name: "auto with formula, stops and an environment override is valid",
			mutate: func(c *config.Config) {
				c.Automation = config.AutomationConfig{
					Mode:    "auto",
					PRTitle: "formula",
					Stops:   []string{"verification", "package", "queue", "push", "pr"},
					Environments: map[string]config.AutomationEnvConfig{
						"Release/*": {Mode: "manual"},
						"UAT":       {},
					},
				}
			},
		},
		{
			name: "ai title with ai enabled is valid",
			mutate: func(c *config.Config) {
				c.AI = config.AIConfig{Enabled: true, Endpoint: "http://localhost:11434", Model: "m"}
				c.Automation.PRTitle = "ai"
			},
		},
		{
			name:    "unknown mode",
			mutate:  func(c *config.Config) { c.Automation.Mode = "automatic" },
			wantErr: `config: automation.mode "automatic" must be auto or manual`,
		},
		{
			name:    "unknown prTitle",
			mutate:  func(c *config.Config) { c.Automation.PRTitle = "llm" },
			wantErr: `config: automation.prTitle "llm" must be formula or ai`,
		},
		{
			name:    "unknown stop",
			mutate:  func(c *config.Config) { c.Automation.Stops = []string{"queue", "plan"} },
			wantErr: `config: automation.stops entry "plan" is not a checkpoint (allowed: verification, package, codeAnalyzer, profileGuard, queue, push, pr)`,
		},
		{
			name: "unknown environment mode",
			mutate: func(c *config.Config) {
				c.Automation.Environments = map[string]config.AutomationEnvConfig{"UAT": {Mode: "off"}}
			},
			wantErr: `config: automation.environments "UAT" has mode "off", must be auto or manual`,
		},
		{
			name:    "ai title without ai enabled",
			mutate:  func(c *config.Config) { c.Automation.PRTitle = "ai" },
			wantErr: `config: automation.prTitle is ai but ai is not enabled`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			tt.mutate(&cfg)

			err := cfg.Validate()
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}
				return
			}
			if err == nil || err.Error() != tt.wantErr {
				t.Fatalf("Validate() = %v, want %q", err, tt.wantErr)
			}
		})
	}
}
