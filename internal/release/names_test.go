package release_test

import (
	"testing"

	"github.com/malavolta/DeployDeck/internal/release"
)

func TestTicketOf(t *testing.T) {
	patterns := []string{`OTACUPYR-?[0-9]+`}

	tests := []struct {
		name     string
		branch   string
		patterns []string
		want     string
	}{
		{name: "exact", branch: "refactor/OTACUPYR-2371-UAT", patterns: patterns, want: "OTACUPYR-2371"},
		{name: "case-insensitive match", branch: "UserStory/Otacupyr-2354-V2", patterns: patterns, want: "OTACUPYR-2354"},
		{name: "normalized without dash", branch: "feature/otacupyr2371", patterns: patterns, want: "OTACUPYR-2371"},
		{name: "lowercase branch", branch: "fix/otacupyr-1636-release", patterns: patterns, want: "OTACUPYR-1636"},
		{name: "no match", branch: "feature/INSS_Agente_VirtualV6-INT", patterns: patterns, want: ""},
		{name: "no patterns", branch: "refactor/OTACUPYR-2371", patterns: nil, want: ""},
		{
			name:     "invalid regex skipped",
			branch:   "refactor/OTACUPYR-2371",
			patterns: []string{`([A-Z`, `OTACUPYR-?[0-9]+`},
			want:     "OTACUPYR-2371",
		},
		{
			name:     "first pattern that matches wins",
			branch:   "feature/ABC-1-OTACUPYR-9",
			patterns: []string{`OTACUPYR-?[0-9]+`, `ABC-[0-9]+`},
			want:     "OTACUPYR-9",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := release.TicketOf(tt.branch, tt.patterns); got != tt.want {
				t.Fatalf("TicketOf(%q, %q) = %q, want %q", tt.branch, tt.patterns, got, tt.want)
			}
		})
	}
}

func TestBaseName(t *testing.T) {
	environments := []string{"INT", "INTEG", "UAT", "UAT2"}

	tests := []struct {
		branch string
		want   string
	}{
		// Every example of S6, verbatim.
		{branch: "x-UAT", want: "x"},
		{branch: "x-INT2", want: "x"},
		{branch: "x-UAT-V2", want: "x"},
		{branch: "x-UAT-2", want: "x"},
		{branch: "x-V2-UAT", want: "x-V2"},
		{branch: "x-INTEG", want: "x"},
		{branch: "x", want: "x"},

		{branch: "feature/INSS_Agente_VirtualV6-INT", want: "feature/INSS_Agente_VirtualV6"},
		{branch: "refactor/OTACUPYR-2371_uat", want: "refactor/OTACUPYR-2371"},
		{branch: "x-UATX", want: "x-UATX"},
		{branch: "x-UAT-fix", want: "x-UAT-fix"},
	}

	for _, tt := range tests {
		t.Run(tt.branch, func(t *testing.T) {
			if got := release.BaseName(tt.branch, environments); got != tt.want {
				t.Fatalf("BaseName(%q) = %q, want %q", tt.branch, got, tt.want)
			}
		})
	}
}

func TestBaseNameWithoutEnvironmentsKeepsTheBranch(t *testing.T) {
	if got := release.BaseName("x-UAT", nil); got != "x-UAT" {
		t.Fatalf("BaseName with no environments = %q, want %q", got, "x-UAT")
	}
}

func TestBaseNameQuotesEnvironmentNames(t *testing.T) {
	// "U.T" must be matched literally, not as a regex wildcard.
	environments := []string{"U.T"}
	if got := release.BaseName("x-UAT", environments); got != "x-UAT" {
		t.Fatalf("BaseName(x-UAT) = %q, want it unchanged", got)
	}
	if got := release.BaseName("x-U.T", environments); got != "x" {
		t.Fatalf("BaseName(x-U.T) = %q, want %q", got, "x")
	}
}
