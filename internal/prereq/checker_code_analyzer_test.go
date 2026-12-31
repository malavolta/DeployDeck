package prereq

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/malavolta/DeployDeck/internal/config"
	"github.com/malavolta/DeployDeck/internal/exec"
	"github.com/malavolta/DeployDeck/internal/salesforce"
)

func TestCheckCodeAnalyzer_DisabledEmitsNothing(t *testing.T) {
	c := &Checker{Config: config.Config{}}
	checks, err := c.CheckCodeAnalyzer(context.Background())
	if err != nil {
		t.Fatalf("CheckCodeAnalyzer: %v", err)
	}
	if len(checks) != 0 {
		t.Fatalf("expected no checks when disabled, got %+v", checks)
	}
}

func TestCheckCodeAnalyzer_MissingPluginAndConfigBlock(t *testing.T) {
	dir := t.TempDir()
	enabled := true
	fr := exec.NewFakeRunner()
	fr.When("sf", []string{"plugins", "--json"}, exec.CommandResult{ExitCode: 0, Stdout: []byte(`[]`)})
	sf := salesforce.New(fr)
	c := &Checker{
		GitRoot:    dir,
		ProjectDir: dir,
		SF:         sf,
		Config:     config.Config{CodeAnalyzer: config.CodeAnalyzerConfig{Enabled: &enabled}},
	}
	checks, err := c.CheckCodeAnalyzer(context.Background())
	if err != nil {
		t.Fatalf("CheckCodeAnalyzer: %v", err)
	}
	if len(checks) != 2 {
		t.Fatalf("expected 2 checks, got %+v", checks)
	}
	if checks[0].Name != NameCodeAnalyzerPlugin || checks[0].Status != StatusBlocking {
		t.Errorf("checks[0] = %+v, want blocking %s", checks[0], NameCodeAnalyzerPlugin)
	}
	if checks[0].FixCommand != FixCommandCodeAnalyzerInstall {
		t.Errorf("checks[0].FixCommand = %q, want %q", checks[0].FixCommand, FixCommandCodeAnalyzerInstall)
	}
	if checks[1].Name != NameCodeAnalyzerConfig || checks[1].Status != StatusBlocking {
		t.Errorf("checks[1] = %+v, want blocking %s", checks[1], NameCodeAnalyzerConfig)
	}
}

func TestCheckCodeAnalyzer_InstalledAndConfigPresentOK(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "code-analyzer.yml"), []byte("engines: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	enabled := true
	fr := exec.NewFakeRunner()
	fr.When("sf", []string{"plugins", "--json"}, exec.CommandResult{ExitCode: 0, Stdout: []byte(`[{"name":"@salesforce/plugin-code-analyzer","version":"5.2.0"}]`)})
	sf := salesforce.New(fr)
	c := &Checker{
		GitRoot:    dir,
		ProjectDir: dir,
		SF:         sf,
		Config:     config.Config{CodeAnalyzer: config.CodeAnalyzerConfig{Enabled: &enabled}},
	}
	checks, err := c.CheckCodeAnalyzer(context.Background())
	if err != nil {
		t.Fatalf("CheckCodeAnalyzer: %v", err)
	}
	if len(checks) != 2 {
		t.Fatalf("expected 2 checks, got %+v", checks)
	}
	for _, ch := range checks {
		if ch.Status != StatusOK {
			t.Errorf("expected OK check, got %+v", ch)
		}
	}
}
