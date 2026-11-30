package config_test

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/malavolta/DeployDeck/internal/config"
)

// TestConfig_Validate_Release pins release-board S4's validation rules and
// their exact error texts. An empty wantErr means the row must validate.
func TestConfig_Validate_Release(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(c *config.Config)
		wantErr string
	}{
		{
			name:   "omitted release section passes",
			mutate: func(c *config.Config) {},
		},
		{
			name: "fully configured release section passes",
			mutate: func(c *config.Config) {
				c.Release = config.ReleaseConfig{
					Environments:      []string{"INT", "INTEG", "UAT", "UAT2"},
					BranchPattern:     "Release/*",
					CandidateRequires: []string{"UAT", "UAT2"},
					Window:            "6w",
				}
			},
		},
		{
			name: "date window passes",
			mutate: func(c *config.Config) {
				c.Release.Window = "2026-10-23"
			},
		},
		{
			name: "environments with an empty entry fails",
			mutate: func(c *config.Config) {
				c.Release.Environments = []string{"INT", "", "UAT"}
			},
			wantErr: "config: release.environments has an empty entry",
		},
		{
			name: "invalid branchPattern glob fails",
			mutate: func(c *config.Config) {
				c.Release.BranchPattern = "Release/["
			},
			wantErr: `config: release.branchPattern "Release/[" is not a valid glob`,
		},
		{
			name: "invalid window fails",
			mutate: func(c *config.Config) {
				c.Release.Window = "6x"
			},
			wantErr: `config: release.window "6x" is invalid (use Nd, Nw, Nm or YYYY-MM-DD)`,
		},
		{
			name: "zero window fails",
			mutate: func(c *config.Config) {
				c.Release.Window = "0d"
			},
			wantErr: `config: release.window "0d" is invalid (use Nd, Nw, Nm or YYYY-MM-DD)`,
		},
		{
			name: "candidateRequires outside explicit environments fails",
			mutate: func(c *config.Config) {
				c.Release.Environments = []string{"INT", "UAT"}
				c.Release.CandidateRequires = []string{"UAT", "UAT2"}
			},
			wantErr: `config: release.candidateRequires entry "UAT2" is not in release.environments`,
		},
		{
			name: "candidateRequires outside derived environments fails",
			mutate: func(c *config.Config) {
				c.Branches = map[string]string{"integration": "INT", "uat": "UAT", "production": "main"}
				c.Release.CandidateRequires = []string{"main"}
			},
			wantErr: `config: release.candidateRequires entry "main" is not in release.environments`,
		},
		{
			name: "candidateRequires inside derived environments passes",
			mutate: func(c *config.Config) {
				c.Branches = map[string]string{"integration": "INT", "uat": "UAT", "production": "main"}
				c.Release.CandidateRequires = []string{"INT"}
			},
		},
		{
			// The derived candidateRequires ([branches.uat]) is never
			// checked: only an explicitly set list is.
			name: "derived candidateRequires is not checked against explicit environments",
			mutate: func(c *config.Config) {
				c.Branches = map[string]string{"integration": "INT", "uat": "UAT"}
				c.Release.Environments = []string{"INT"}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			tt.mutate(&cfg)

			err := cfg.Validate()
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("expected Validate() to return nil, got: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected Validate() error %q, got nil", tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("Validate() error = %q, want it to contain %q", err.Error(), tt.wantErr)
			}
		})
	}
}

func TestLoad_OmittedReleaseSectionStaysZeroValuedAndValid(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, dir, `
branches:
  integration: INT
  uat: UAT
  production: main
`)

	cfg, err := config.Load(dir)
	if err != nil {
		t.Fatalf("Load() returned unexpected error: %v", err)
	}

	if !reflect.DeepEqual(cfg.Release, config.ReleaseConfig{}) {
		t.Errorf("Release = %+v, want the zero value", cfg.Release)
	}
	if err := cfg.Validate(); err != nil {
		t.Errorf("Validate() returned unexpected error: %v", err)
	}
}

func TestLoad_ParsesReleaseSection(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, dir, `
branches:
  integration: INT
  uat: UAT
  production: main

release:
  environments: [INT, INTEG, UAT, UAT2]
  branchPattern: "Rel/*"
  candidateRequires: [UAT, UAT2]
  window: 6w
`)

	cfg, err := config.Load(dir)
	if err != nil {
		t.Fatalf("Load() returned unexpected error: %v", err)
	}

	want := config.ReleaseConfig{
		Environments:      []string{"INT", "INTEG", "UAT", "UAT2"},
		BranchPattern:     "Rel/*",
		CandidateRequires: []string{"UAT", "UAT2"},
		Window:            "6w",
	}
	if !reflect.DeepEqual(cfg.Release, want) {
		t.Errorf("Release = %+v, want %+v", cfg.Release, want)
	}
	if err := cfg.Validate(); err != nil {
		t.Errorf("Validate() returned unexpected error: %v", err)
	}
}

func TestConfig_ReleaseEnvironments(t *testing.T) {
	tests := []struct {
		name     string
		branches map[string]string
		explicit []string
		want     []string
	}{
		{
			name:     "explicit list wins, order kept",
			branches: map[string]string{"integration": "INT", "uat": "UAT", "production": "main"},
			explicit: []string{"UAT2", "INT"},
			want:     []string{"UAT2", "INT"},
		},
		{
			name:     "derived: integration, then uat",
			branches: map[string]string{"integration": "INT", "uat": "UAT", "production": "main"},
			want:     []string{"INT", "UAT"},
		},
		{
			name:     "derived: extra keys sorted by key between integration and uat",
			branches: map[string]string{"integration": "INT", "integ": "INTEG", "uat": "UAT", "production": "main"},
			want:     []string{"INT", "INTEG", "UAT"},
		},
		{
			name:     "derived: several extra keys are ordered by key, not by value",
			branches: map[string]string{"uat": "UAT", "zeta": "A", "alpha": "Z", "integration": "INT"},
			want:     []string{"INT", "Z", "A", "UAT"},
		},
		{
			name:     "derived: empty values dropped",
			branches: map[string]string{"integration": "", "integ": "INTEG", "other": "", "uat": "UAT"},
			want:     []string{"INTEG", "UAT"},
		},
		{
			name:     "derived: duplicates dropped, first occurrence kept",
			branches: map[string]string{"integration": "INT", "integ": "INT", "uat2": "UAT", "uat": "UAT"},
			want:     []string{"INT", "UAT"},
		},
		{
			name:     "derived: only production configured gives none",
			branches: map[string]string{"production": "main"},
			want:     nil,
		},
		{
			name: "derived: no branches gives none",
			want: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := config.Config{
				Branches: tt.branches,
				Release:  config.ReleaseConfig{Environments: tt.explicit},
			}

			got := cfg.ReleaseEnvironments()
			if len(got) != len(tt.want) || (len(got) > 0 && !reflect.DeepEqual(got, tt.want)) {
				t.Errorf("ReleaseEnvironments() = %v, want %v", got, tt.want)
			}
			if !reflect.DeepEqual(cfg.Release.Environments, tt.explicit) {
				t.Errorf("config was mutated: Release.Environments = %v, want %v", cfg.Release.Environments, tt.explicit)
			}
		})
	}
}

func TestConfig_ReleaseBranchPattern(t *testing.T) {
	if config.DefaultReleaseBranchPattern != "Release/*" {
		t.Errorf("DefaultReleaseBranchPattern = %q, want %q", config.DefaultReleaseBranchPattern, "Release/*")
	}

	derived := config.Config{}
	if got := derived.ReleaseBranchPattern(); got != "Release/*" {
		t.Errorf("ReleaseBranchPattern() = %q, want %q", got, "Release/*")
	}
	if derived.Release.BranchPattern != "" {
		t.Errorf("config was mutated: Release.BranchPattern = %q", derived.Release.BranchPattern)
	}

	explicit := config.Config{Release: config.ReleaseConfig{BranchPattern: "Rel/*"}}
	if got := explicit.ReleaseBranchPattern(); got != "Rel/*" {
		t.Errorf("ReleaseBranchPattern() = %q, want %q", got, "Rel/*")
	}
}

func TestConfig_ReleaseCandidateRequires(t *testing.T) {
	tests := []struct {
		name     string
		branches map[string]string
		explicit []string
		want     []string
	}{
		{
			name:     "explicit list wins",
			branches: map[string]string{"uat": "UAT"},
			explicit: []string{"UAT", "UAT2"},
			want:     []string{"UAT", "UAT2"},
		},
		{
			name:     "derived from branches.uat",
			branches: map[string]string{"integration": "INT", "uat": "UAT"},
			want:     []string{"UAT"},
		},
		{
			name:     "no uat branch gives nil",
			branches: map[string]string{"integration": "INT"},
			want:     nil,
		},
		{
			name:     "empty uat branch gives nil",
			branches: map[string]string{"uat": ""},
			want:     nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := config.Config{
				Branches: tt.branches,
				Release:  config.ReleaseConfig{CandidateRequires: tt.explicit},
			}

			got := cfg.ReleaseCandidateRequires()
			if tt.want == nil {
				if got != nil {
					t.Errorf("ReleaseCandidateRequires() = %v, want nil", got)
				}
			} else if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("ReleaseCandidateRequires() = %v, want %v", got, tt.want)
			}
			if !reflect.DeepEqual(cfg.Release.CandidateRequires, tt.explicit) {
				t.Errorf("config was mutated: Release.CandidateRequires = %v, want %v", cfg.Release.CandidateRequires, tt.explicit)
			}
		})
	}
}

func TestParseReleaseWindow(t *testing.T) {
	loc := time.FixedZone("UTC+1", 3600)
	now := time.Date(2026, time.November, 26, 12, 55, 0, 0, loc)

	valid := []struct {
		value string
		want  time.Time
	}{
		{"10d", time.Date(2026, time.November, 16, 12, 55, 0, 0, loc)},
		{"1d", time.Date(2026, time.November, 25, 12, 55, 0, 0, loc)},
		{"6w", time.Date(2026, time.October, 15, 12, 55, 0, 0, loc)},
		{"2m", time.Date(2026, time.September, 26, 12, 55, 0, 0, loc)},
		{"2026-10-23", time.Date(2026, time.October, 23, 0, 0, 0, 0, loc)},
	}
	for _, tt := range valid {
		t.Run("valid "+tt.value, func(t *testing.T) {
			got, err := config.ParseReleaseWindow(tt.value, now)
			if err != nil {
				t.Fatalf("ParseReleaseWindow(%q) returned unexpected error: %v", tt.value, err)
			}
			if !got.Equal(tt.want) {
				t.Errorf("ParseReleaseWindow(%q) = %s, want %s", tt.value, got, tt.want)
			}
			if got.Location() != loc {
				t.Errorf("ParseReleaseWindow(%q) location = %s, want %s", tt.value, got.Location(), loc)
			}
		})
	}

	for _, value := range []string{"", "0d", "-1w", "6x", "abc", "2026-13-40", "d", "6", " 6w", "6W", "1.5d"} {
		t.Run("invalid "+value, func(t *testing.T) {
			got, err := config.ParseReleaseWindow(value, now)
			if err == nil {
				t.Fatalf("ParseReleaseWindow(%q) = %s, want an error", value, got)
			}
			if !got.IsZero() {
				t.Errorf("ParseReleaseWindow(%q) returned %s alongside an error, want the zero time", value, got)
			}
		})
	}
}
