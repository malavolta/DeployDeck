package prereq

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/malavolta/DeployDeck/internal/salesforce"
)

const (
	// NameCodeAnalyzerPlugin is the PrereqCheck.Name emitted when checking the
	// Salesforce Code Analyzer plugin. internal/app matches this exact name to
	// offer interactive plugin installation on StatePrereqCheck.
	NameCodeAnalyzerPlugin = "code-analyzer plugin"
	// NameCodeAnalyzerConfig is the PrereqCheck.Name emitted when checking the
	// project's Code Analyzer configuration file.
	NameCodeAnalyzerConfig = "code-analyzer config"
	// FixCommandCodeAnalyzerInstall is the command suggested (and optionally
	// run after user confirmation) to install the plugin.
	FixCommandCodeAnalyzerInstall = "sf plugins install code-analyzer"
)

// CheckCodeAnalyzer verifies that the `code-analyzer` Salesforce CLI plugin is
// installed and that the configured code-analyzer.yml exists in ProjectDir
// when Config.CodeAnalyzer.IsEnabled() is true. Both checks are blocking so
// missing requirements fail upfront during doctor / StatePrereqCheck.
func (c *Checker) CheckCodeAnalyzer(ctx context.Context) ([]PrereqCheck, error) {
	if !c.Config.CodeAnalyzer.IsEnabled() {
		return nil, nil
	}

	var checks []PrereqCheck

	if c.SF != nil {
		plugins, err := c.SF.Plugins(ctx)
		if err != nil {
			checks = append(checks, PrereqCheck{
				Name:       NameCodeAnalyzerPlugin,
				Status:     StatusBlocking,
				Detail:     fmt.Sprintf("could not list sf plugins: %v", err),
				FixCommand: FixCommandCodeAnalyzerInstall,
			})
		} else {
			checks = append(checks, codeAnalyzerPluginCheck(plugins))
		}
	}

	projectDir := c.ProjectDir
	if projectDir == "" {
		projectDir = c.GitRoot
	}
	if projectDir != "" {
		cfgFile := c.Config.CodeAnalyzer.EffectiveConfigFile()
		cfgPath := filepath.Join(projectDir, filepath.FromSlash(cfgFile))
		if _, err := os.Stat(cfgPath); err != nil {
			checks = append(checks, PrereqCheck{
				Name:       NameCodeAnalyzerConfig,
				Status:     StatusBlocking,
				Detail:     fmt.Sprintf("%s not found in %s", cfgFile, projectDir),
				FixCommand: fmt.Sprintf("create %s or set codeAnalyzer.enabled: false in deploydeck.yaml", cfgFile),
			})
		} else {
			checks = append(checks, PrereqCheck{
				Name:   NameCodeAnalyzerConfig,
				Status: StatusOK,
				Detail: cfgFile,
			})
		}
	}

	return checks, nil
}

func codeAnalyzerPluginCheck(plugins []salesforce.Plugin) PrereqCheck {
	for _, p := range plugins {
		if p.Name == "code-analyzer" || p.Name == "@salesforce/plugin-code-analyzer" {
			return PrereqCheck{
				Name:   NameCodeAnalyzerPlugin,
				Status: StatusOK,
				Detail: fmt.Sprintf("code-analyzer %s", p.Version),
			}
		}
	}
	return PrereqCheck{
		Name:       NameCodeAnalyzerPlugin,
		Status:     StatusBlocking,
		Detail:     "code-analyzer plugin is not installed",
		FixCommand: FixCommandCodeAnalyzerInstall,
	}
}
