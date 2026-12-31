package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProfileGuard_DefaultsAndOverrides(t *testing.T) {
	var bare Config
	if bare.ProfileGuard.IsEnabled() {
		t.Error("bare Config{} literal must keep profileGuard disabled")
	}

	dir := t.TempDir()
	yaml := `
branches:
  integration: INT
sandboxes:
  INT:
    alias: INT_SBX
    testLevel: RunLocalTests
`
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.ProfileGuard.IsEnabled() {
		t.Error("expected profileGuard.enabled to default to true")
	}

	yamlOff := yaml + "\nprofileGuard:\n  enabled: false\nautomation:\n  stops:\n    - profileGuard\n"
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(yamlOff), 0o600); err != nil {
		t.Fatal(err)
	}
	cfgOff, err := Load(dir)
	if err != nil {
		t.Fatalf("Load override: %v", err)
	}
	if cfgOff.ProfileGuard.IsEnabled() {
		t.Error("expected profileGuard.enabled=false")
	}
	if !cfgOff.AutomationFor("INT").StopsAt(CheckpointProfileGuard) {
		t.Error("expected automation.stops to include profileGuard")
	}
	if err := cfgOff.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}
