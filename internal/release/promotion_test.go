package release_test

import (
	"reflect"
	"regexp"
	"testing"

	"github.com/malavolta/DeployDeck/internal/release"
)

// defaultPromotionShape is what the default branchFormat
// ("deploy/{{ticket}}-to-{{target}}") compiles to.
var defaultPromotionShape = regexp.MustCompile(`^deploy/[^/]+-to-[^/]+$`)

// demoOptions is the configuration of the repository of L9: two
// environments, DEMO tickets, and the default promotion-branch shape.
func demoOptions() release.Options {
	return release.Options{
		Environments:      []string{"INT", "UAT"},
		Production:        "main",
		ReleasePattern:    "Release/*",
		CandidateRequires: []string{"UAT"},
		TicketPatterns:    []string{`DEMO-?[0-9]+`},
		Now:               testNow,
		IsPromotionBranch: defaultPromotionShape.MatchString,
	}
}

// demoMerges is DEMO-2 promoted to INT and then, more recently, to UAT.
func demoMerges() []release.Merge {
	return []release.Merge{
		merge("INT", "deploy/DEMO-2-to-INT", 16, day(30)),
		merge("UAT", "deploy/DEMO-2-to-UAT", 17, day(31)),
	}
}

func TestClassifyPromotionBranchShowsItsBaseBranch(t *testing.T) {
	promotions := []string{"deploy/DEMO-2-to-INT", "deploy/DEMO-2-to-UAT", "INT", "UAT", "main"}

	tests := []struct {
		name    string
		remotes []string // added to the promotion, environment and production branches
		adjust  func(*release.Options)
		want    string
	}{
		{
			name:    "unique base branch",
			remotes: []string{"DEMO-2-mi-cambio"},
			want:    "DEMO-2-mi-cambio",
		},
		{
			name: "no other branch of the ticket keeps the source",
			want: "deploy/DEMO-2-to-UAT",
		},
		{
			name:    "branches of other tickets are not candidates",
			remotes: []string{"DEMO-20-otro", "DEMO-3-mi-cambio"},
			want:    "deploy/DEMO-2-to-UAT",
		},
		{
			name:    "two candidates keep the source",
			remotes: []string{"DEMO-2-a", "DEMO-2-b"},
			want:    "deploy/DEMO-2-to-UAT",
		},
		{
			name:    "ticket matching is case-insensitive and the remote spelling is kept",
			remotes: []string{"Feature/demo-2-Mi-Cambio"},
			want:    "Feature/demo-2-Mi-Cambio",
		},
		{
			name:    "a branch with an environment suffix is not a candidate",
			remotes: []string{"DEMO-2-mi-cambio", "DEMO-2-mi-cambio-UAT", "DEMO-2-mi-cambio_int2"},
			want:    "DEMO-2-mi-cambio",
		},
		{
			name:    "only suffixed branches keep the source",
			remotes: []string{"DEMO-2-mi-cambio-UAT"},
			want:    "deploy/DEMO-2-to-UAT",
		},
		{
			name:    "a release branch is not a candidate",
			remotes: []string{"DEMO-2-mi-cambio", "Release/DEMO-2"},
			want:    "DEMO-2-mi-cambio",
		},
		{
			name:    "the production branch is not a candidate",
			remotes: []string{"DEMO-2-mi-cambio", "DEMO-2-prod"},
			adjust:  func(o *release.Options) { o.Production = "DEMO-2-prod" },
			want:    "DEMO-2-mi-cambio",
		},
		{
			name:    "an environment branch is not a candidate",
			remotes: []string{"DEMO-2-mi-cambio", "DEMO-2-stage"},
			adjust: func(o *release.Options) {
				o.Environments = []string{"INT", "DEMO-2-stage", "UAT"}
			},
			want: "DEMO-2-mi-cambio",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := demoOptions()
			if tt.adjust != nil {
				tt.adjust(&opts)
			}
			facts := factsWith(demoMerges(), nil, nil)
			facts.RemoteBranches = append(append([]string(nil), promotions...), tt.remotes...)

			board := release.Classify(facts, opts)

			if !reflect.DeepEqual(keysOf(board.Stories), []string{"DEMO-2"}) {
				t.Fatalf("keys = %v, want [DEMO-2]", keysOf(board.Stories))
			}
			story := board.Stories[0]
			if story.Branch != tt.want {
				t.Errorf("Branch = %q, want %q", story.Branch, tt.want)
			}
			if story.State != release.StateCandidate {
				t.Errorf("State = %v, want StateCandidate", story.State)
			}
			// S9 prints the source of each merge: it is never rewritten.
			if got := story.Merges["UAT"]; len(got) != 1 || got[0].Branch != "deploy/DEMO-2-to-UAT" {
				t.Errorf("Merges[UAT] = %+v, want the deploy/DEMO-2-to-UAT merge untouched", got)
			}
			if got := story.Merges["INT"]; len(got) != 1 || got[0].Branch != "deploy/DEMO-2-to-INT" {
				t.Errorf("Merges[INT] = %+v, want the deploy/DEMO-2-to-INT merge untouched", got)
			}
		})
	}
}

// The base of a row comes from its MOST RECENT merge source: an older
// promotion merge does not turn a newer suffixed source into a lookup.
func TestClassifyPromotionLookupOnlyForTheMostRecentSource(t *testing.T) {
	facts := factsWith([]release.Merge{
		merge("INT", "deploy/DEMO-2-to-INT", 16, day(30)),
		merge("UAT", "fix/DEMO-2-retry-UAT", 17, day(31)),
	}, nil, nil)
	facts.RemoteBranches = []string{"DEMO-2-mi-cambio", "INT", "UAT", "main"}

	story := storyByKey(t, release.Classify(facts, demoOptions()), "DEMO-2")

	if story.Branch != "fix/DEMO-2-retry" {
		t.Errorf("Branch = %q, want fix/DEMO-2-retry", story.Branch)
	}
}

// A promotion source with no ticket is keyed by its own name: the suffix
// rule must not cut "-UAT" off it, here or when it is looked up in
// production and in the release branch.
func TestClassifyNoTicketPromotionBranchKeepsItsName(t *testing.T) {
	opts := demoOptions()
	opts.ReleaseBranch = "Release/Next"
	facts := factsWith(
		[]release.Merge{
			merge("UAT", "deploy/hotfix-to-UAT", 1, day(3)),
			merge("UAT", "deploy/parche-to-UAT", 2, day(4)),
		},
		// Reached production before the window, so they add no rows. The
		// same name in a different case is the same row; the
		// "deploy/parche-to" of the suffix rule is not.
		[]release.Merge{
			merge("", "Deploy/Hotfix-to-UAT", 3, day(-5)),
			merge("", "deploy/parche-to", 4, day(-5)),
		},
		[]release.Merge{merge("", "deploy/parche-to-UAT", 5, day(6))},
	)
	facts.RemoteBranches = []string{"INT", "UAT", "main", "Release/Next"}
	insensitive := regexp.MustCompile(`(?i)^deploy/[^/]+-to-[^/]+$`)
	opts.IsPromotionBranch = insensitive.MatchString

	board := release.Classify(facts, opts)

	want := []string{"deploy/hotfix-to-UAT", "deploy/parche-to-UAT"}
	if !reflect.DeepEqual(keysOf(board.Stories), want) {
		t.Fatalf("keys = %v, want %v", keysOf(board.Stories), want)
	}

	hotfix := storyByKey(t, board, "deploy/hotfix-to-UAT")
	if hotfix.State != release.StateNoTicket || hotfix.Branch != "deploy/hotfix-to-UAT" {
		t.Errorf("hotfix State/Branch = %v/%q, want StateNoTicket/deploy/hotfix-to-UAT", hotfix.State, hotfix.Branch)
	}
	if !hotfix.InProduction || hotfix.InRelease {
		t.Errorf("hotfix InProduction/InRelease = %v/%v, want true/false", hotfix.InProduction, hotfix.InRelease)
	}

	parche := storyByKey(t, board, "deploy/parche-to-UAT")
	if parche.InProduction || !parche.InRelease {
		t.Errorf("parche InProduction/InRelease = %v/%v, want false/true", parche.InProduction, parche.InRelease)
	}
}

// With no promotion predicate nothing changes: the suffix rule applies to
// every source, promotion-shaped or not (the behaviour before S6b).
func TestClassifyWithoutPromotionPredicateKeepsTheSuffixRule(t *testing.T) {
	opts := demoOptions()
	opts.IsPromotionBranch = nil
	facts := factsWith(demoMerges(), nil, nil)
	facts.RemoteBranches = []string{"DEMO-2-mi-cambio", "INT", "UAT", "main"}

	story := storyByKey(t, release.Classify(facts, opts), "DEMO-2")

	if story.Branch != "deploy/DEMO-2-to" {
		t.Errorf("Branch = %q, want deploy/DEMO-2-to", story.Branch)
	}
}

// A promotion predicate does not touch the sources it does not match.
func TestClassifyPromotionPredicateLeavesOtherSourcesAlone(t *testing.T) {
	facts := factsWith([]release.Merge{
		merge("UAT", "feature/DEMO-3-UAT", 1, day(3)),
		merge("UAT", "feature/plain-UAT-2", 2, day(3)),
	}, nil, nil)
	facts.RemoteBranches = []string{"DEMO-3-otra", "feature/DEMO-3", "INT", "UAT", "main"}

	board := release.Classify(facts, demoOptions())

	if got := storyByKey(t, board, "DEMO-3").Branch; got != "feature/DEMO-3" {
		t.Errorf("DEMO-3 Branch = %q, want feature/DEMO-3", got)
	}
	if got := storyByKey(t, board, "feature/plain").Branch; got != "feature/plain" {
		t.Errorf("no-ticket Branch = %q, want feature/plain", got)
	}
}

// --- CompareBases --------------------------------------------------------------

// comparePromotion classifies env merges with the DEMO options and runs
// CompareBases with the fake.
func comparePromotion(t *testing.T, g *fakeGit, opts release.Options, remotes []string, env ...release.Merge) release.Board {
	t.Helper()
	facts := factsWith(env, nil, nil)
	facts.RemoteBranches = remotes
	board := release.Classify(facts, opts)
	release.CompareBases(t.Context(), g, "/repo", &board, facts, opts)
	return board
}

func TestCompareBasesPromotionBranchUsesItsUniqueBase(t *testing.T) {
	remotes := []string{"DEMO-2-mi-cambio", "deploy/DEMO-2-to-INT", "deploy/DEMO-2-to-UAT", "INT", "UAT", "main"}
	key := cherryKey("DEMO-2-mi-cambio", "m1")

	tests := []struct {
		name  string
		marks map[string]byte
		want  release.BaseCheck
	}{
		{
			name:  "every commit has an equivalent",
			marks: map[string]byte{"c1": '-', "c2": '-', "c3": '-', "c4": '-', "c5": '-'},
			want:  release.BaseCheck{Status: release.BaseMatches, Total: 5},
		},
		{
			name:  "a commit without equivalent",
			marks: map[string]byte{"c1": '-', "c2": '+', "c3": '-', "c4": '-', "c5": '+'},
			want:  release.BaseCheck{Status: release.BaseDiffers, Total: 5, Unmatched: 2},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := &fakeGit{
				cherry: map[string]map[string]byte{key: tt.marks},
				count:  map[string]int{countKey("m1"): 5},
			}

			board := comparePromotion(t, g, demoOptions(), remotes, uatMerge("deploy/DEMO-2-to-UAT", "m1", 3))

			if want := []string{"cherry " + key, "count " + countKey("m1")}; !reflect.DeepEqual(g.calls, want) {
				t.Fatalf("calls = %v, want %v", g.calls, want)
			}
			story := storyByKey(t, board, "DEMO-2")
			if story.Base != tt.want {
				t.Errorf("Base = %+v, want %+v", story.Base, tt.want)
			}
			if story.State != release.StateCandidate {
				t.Errorf("State = %v, want it to stay StateCandidate", story.State)
			}
		})
	}
}

func TestCompareBasesPromotionBranchUsesTheRemoteSpelling(t *testing.T) {
	key := cherryKey("Feature/demo-2-Mi-Cambio", "m1")
	g := &fakeGit{
		cherry: map[string]map[string]byte{key: {"c1": '-'}},
		count:  map[string]int{countKey("m1"): 1},
	}

	board := comparePromotion(t, g, demoOptions(),
		[]string{"Feature/demo-2-Mi-Cambio", "deploy/DEMO-2-to-UAT", "INT", "UAT", "main"},
		uatMerge("deploy/DEMO-2-to-UAT", "m1", 3))

	if !g.called("cherry " + key) {
		t.Fatalf("calls = %v, want a cherry against %s", g.calls, key)
	}
	want := release.BaseCheck{Status: release.BaseMatches, Total: 1}
	if got := storyByKey(t, board, "DEMO-2").Base; got != want {
		t.Errorf("Base = %+v, want %+v", got, want)
	}
}

func TestCompareBasesPromotionBranchWithoutCandidateIsMissing(t *testing.T) {
	g := &fakeGit{}

	// The only other DEMO-2 branch carries an environment suffix.
	board := comparePromotion(t, g, demoOptions(),
		[]string{"deploy/DEMO-2-to-INT", "deploy/DEMO-2-to-UAT", "DEMO-2-mi-cambio-UAT", "DEMO-3-otra", "INT", "UAT", "main"},
		uatMerge("deploy/DEMO-2-to-UAT", "m1", 3))

	want := release.BaseCheck{Status: release.BaseMissing}
	if got := storyByKey(t, board, "DEMO-2").Base; got != want {
		t.Fatalf("Base = %+v, want %+v", got, want)
	}
	if len(g.calls) != 0 {
		t.Errorf("calls = %v, want no git call without a base branch", g.calls)
	}
}

func TestCompareBasesPromotionBranchWithTwoCandidatesIsUnknown(t *testing.T) {
	g := &fakeGit{
		cherry: map[string]map[string]byte{
			cherryKey("DEMO-2-a", "m1"): {"c1": '-'},
			cherryKey("DEMO-2-b", "m1"): {"c1": '-'},
		},
		count: map[string]int{countKey("m1"): 1},
	}

	board := comparePromotion(t, g, demoOptions(),
		[]string{"DEMO-2-a", "DEMO-2-b", "deploy/DEMO-2-to-UAT", "INT", "UAT", "main"},
		uatMerge("deploy/DEMO-2-to-UAT", "m1", 3))

	story := storyByKey(t, board, "DEMO-2")
	if want := (release.BaseCheck{Status: release.BaseUnknown}); story.Base != want {
		t.Fatalf("Base = %+v, want %+v", story.Base, want)
	}
	if len(g.calls) != 0 {
		t.Errorf("calls = %v, want no git call when the base is ambiguous", g.calls)
	}
	if story.State != release.StateCandidate {
		t.Errorf("State = %v, want it to stay StateCandidate", story.State)
	}
}

func TestCompareBasesSumsAPromotionMergeAndASuffixedMerge(t *testing.T) {
	g := &fakeGit{
		cherry: map[string]map[string]byte{
			cherryKey("DEMO-2-mi-cambio", "m1"): {"c1": '-', "c2": '-'},
			cherryKey("DEMO-2-mi-cambio", "m2"): {"c3": '+', "c4": '-', "c5": '-'},
		},
		count: map[string]int{countKey("m1"): 2, countKey("m2"): 3},
	}

	board := comparePromotion(t, g, demoOptions(),
		[]string{"DEMO-2-mi-cambio", "deploy/DEMO-2-to-UAT", "INT", "UAT", "main"},
		uatMerge("deploy/DEMO-2-to-UAT", "m1", 5),
		uatMerge("DEMO-2-mi-cambio-UAT", "m2", 3),
	)

	want := release.BaseCheck{Status: release.BaseDiffers, Total: 5, Unmatched: 1}
	if got := storyByKey(t, board, "DEMO-2").Base; got != want {
		t.Fatalf("Base = %+v, want %+v", got, want)
	}
	wantCalls := []string{
		"cherry " + cherryKey("DEMO-2-mi-cambio", "m1"), "count " + countKey("m1"),
		"cherry " + cherryKey("DEMO-2-mi-cambio", "m2"), "count " + countKey("m2"),
	}
	if !reflect.DeepEqual(g.calls, wantCalls) {
		t.Errorf("calls = %v, want %v", g.calls, wantCalls)
	}
}

func TestCompareBasesWithoutPromotionPredicateKeepsTheSuffixRule(t *testing.T) {
	// Before S6b the base of deploy/DEMO-2-to-UAT is "deploy/DEMO-2-to".
	key := cherryKey("deploy/DEMO-2-to", "m1")
	g := &fakeGit{
		cherry: map[string]map[string]byte{key: {"c1": '-'}},
		count:  map[string]int{countKey("m1"): 1},
	}
	opts := demoOptions()
	opts.IsPromotionBranch = nil

	board := comparePromotion(t, g, opts,
		[]string{"DEMO-2-mi-cambio", "deploy/DEMO-2-to", "INT", "UAT", "main"},
		uatMerge("deploy/DEMO-2-to-UAT", "m1", 3))

	if want := []string{"cherry " + key, "count " + countKey("m1")}; !reflect.DeepEqual(g.calls, want) {
		t.Fatalf("calls = %v, want %v", g.calls, want)
	}
	want := release.BaseCheck{Status: release.BaseMatches, Total: 1}
	if got := storyByKey(t, board, "DEMO-2").Base; got != want {
		t.Errorf("Base = %+v, want %+v", got, want)
	}
}

// S6b: a promotion branch aimed at a non-environment target (production) is
// still a promotion branch, so it is never a base candidate.
func TestClassifyPromotionBranchToProductionIsNotACandidate(t *testing.T) {
	facts := release.Facts{
		EnvMerges:      demoMerges(),
		RemoteBranches: []string{"deploy/DEMO-2-to-INT", "deploy/DEMO-2-to-UAT", "deploy/DEMO-2-to-main", "DEMO-2-mi-cambio", "INT", "UAT", "main"},
	}
	board := release.Classify(facts, demoOptions())
	if got := board.Stories[0].Branch; got != "DEMO-2-mi-cambio" {
		t.Fatalf("Branch = %q, want DEMO-2-mi-cambio", got)
	}
}

// S6b: the lookup compares the full normalized ticket, never a prefix of it.
func TestClassifyPromotionLookupDoesNotMatchTicketPrefixes(t *testing.T) {
	opts := demoOptions()
	opts.TicketPatterns = []string{"DEMO-?[0-9]+"}
	facts := release.Facts{
		EnvMerges:      demoMerges(),
		RemoteBranches: []string{"DEMO-21-feature", "DEMO-20-x", "demo2-mi-cambio", "INT", "UAT", "main"},
	}
	board := release.Classify(facts, opts)
	if got := board.Stories[0].Branch; got != "demo2-mi-cambio" {
		t.Fatalf("Branch = %q, want demo2-mi-cambio", got)
	}
}
