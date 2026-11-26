package release_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/malavolta/DeployDeck/internal/release"
)

// uatMerge is a merge into UAT with the two parents CompareBases needs.
func uatMerge(branch, sha string, n int) release.Merge {
	return release.Merge{Env: "UAT", Branch: branch, Date: day(n), SHA: sha, Parents: []string{sha + "^1", sha + "^2"}}
}

func cherryKey(base, sha string) string {
	return "origin/" + base + " " + sha + "^2 " + sha + "^1"
}

// compareBoard classifies env merges and runs CompareBases with the fake.
func compareBoard(t *testing.T, g *fakeGit, remotes []string, env ...release.Merge) release.Board {
	t.Helper()
	opts := baseOptions()
	facts := factsWith(env, nil, nil)
	facts.RemoteBranches = remotes
	board := release.Classify(facts, opts)
	release.CompareBases(context.Background(), g, "/repo", &board, facts, opts)
	return board
}

func TestCompareBasesMatches(t *testing.T) {
	g := &fakeGit{cherry: map[string]map[string]byte{
		cherryKey("feature/OTACUPYR-1", "m1"): {"c1": '-', "c2": '-'},
	}}

	board := compareBoard(t, g, []string{"main", "feature/OTACUPYR-1"}, uatMerge("feature/OTACUPYR-1-UAT", "m1", 3))

	want := release.BaseCheck{Status: release.BaseMatches, Total: 2, Unmatched: 0}
	if got := storyByKey(t, board, "OTACUPYR-1").Base; got != want {
		t.Fatalf("Base = %+v, want %+v", got, want)
	}
}

func TestCompareBasesDiffersWithCounts(t *testing.T) {
	g := &fakeGit{cherry: map[string]map[string]byte{
		cherryKey("UserStory/OTACUPYR-2354-V2", "m1"): {"c1": '+', "c2": '+', "c3": '-', "c4": '+', "c5": '+', "c6": '+'},
	}}

	board := compareBoard(t, g, []string{"UserStory/OTACUPYR-2354-V2"}, uatMerge("UserStory/OTACUPYR-2354-V2-UAT", "m1", 3))

	want := release.BaseCheck{Status: release.BaseDiffers, Total: 6, Unmatched: 5}
	if got := storyByKey(t, board, "OTACUPYR-2354").Base; got != want {
		t.Fatalf("Base = %+v, want %+v", got, want)
	}
}

func TestCompareBasesMissingBase(t *testing.T) {
	g := &fakeGit{}

	board := compareBoard(t, g, []string{"main", "feature/OTACUPYR-9"}, uatMerge("feature/OTACUPYR-1-UAT", "m1", 3))

	want := release.BaseCheck{Status: release.BaseMissing}
	if got := storyByKey(t, board, "OTACUPYR-1").Base; got != want {
		t.Fatalf("Base = %+v, want %+v", got, want)
	}
	if len(g.calls) != 0 {
		t.Errorf("calls = %v, want no git call without a base branch", g.calls)
	}
}

func TestCompareBasesLooksUpBaseCaseInsensitively(t *testing.T) {
	// The remote spells the base differently; the upstream argument must
	// use the actual remote spelling.
	key := cherryKey("Feature/otacupyr-1", "m1")
	g := &fakeGit{cherry: map[string]map[string]byte{key: {"c1": '-'}}}

	board := compareBoard(t, g, []string{"Feature/otacupyr-1"}, uatMerge("feature/OTACUPYR-1-UAT", "m1", 3))

	if !reflect.DeepEqual(g.calls, []string{"cherry " + key}) {
		t.Fatalf("calls = %v, want [cherry %s]", g.calls, key)
	}
	want := release.BaseCheck{Status: release.BaseMatches, Total: 1}
	if got := storyByKey(t, board, "OTACUPYR-1").Base; got != want {
		t.Fatalf("Base = %+v, want %+v", got, want)
	}
}

func TestCompareBasesCherryErrorIsUnknown(t *testing.T) {
	g := &fakeGit{
		cherry: map[string]map[string]byte{
			cherryKey("feature/OTACUPYR-1", "m1"): {"c1": '+', "c2": '-'},
		},
		cherryErr: map[string]error{
			cherryKey("feature/OTACUPYR-1", "m2"): errors.New("git: cherry failed"),
		},
	}

	board := compareBoard(t, g, []string{"feature/OTACUPYR-1"},
		uatMerge("feature/OTACUPYR-1-UAT", "m1", 5),
		uatMerge("feature/OTACUPYR-1-UAT", "m2", 3),
	)

	story := storyByKey(t, board, "OTACUPYR-1")
	want := release.BaseCheck{Status: release.BaseUnknown}
	if story.Base != want {
		t.Fatalf("Base = %+v, want %+v", story.Base, want)
	}
	if story.State != release.StateCandidate {
		t.Errorf("State = %v, want it to stay StateCandidate", story.State)
	}
}

func TestCompareBasesMergeWithoutTwoParentsIsUnknown(t *testing.T) {
	g := &fakeGit{}
	broken := uatMerge("feature/OTACUPYR-1-UAT", "m1", 3)
	broken.Parents = []string{"only"}

	board := compareBoard(t, g, []string{"feature/OTACUPYR-1"}, broken)

	want := release.BaseCheck{Status: release.BaseUnknown}
	if got := storyByKey(t, board, "OTACUPYR-1").Base; got != want {
		t.Fatalf("Base = %+v, want %+v", got, want)
	}
	if len(g.calls) != 0 {
		t.Errorf("calls = %v, want no cherry for a merge without a second parent", g.calls)
	}
}

func TestCompareBasesSumsOverMergesThatHaveABase(t *testing.T) {
	g := &fakeGit{cherry: map[string]map[string]byte{
		cherryKey("feature/OTACUPYR-1", "m1"):    {"c1": '-', "c2": '+'},
		cherryKey("feature/OTACUPYR-1", "m2"):    {"c3": '-', "c4": '-', "c5": '-'},
		cherryKey("feature/OTACUPYR-1-V2", "m4"): {"c6": '+'},
	}}

	board := compareBoard(t, g, []string{"feature/OTACUPYR-1", "feature/OTACUPYR-1-V2"},
		uatMerge("feature/OTACUPYR-1-UAT", "m1", 5),
		uatMerge("feature/OTACUPYR-1-UAT", "m2", 4),
		// No base branch for this one: left out of the totals.
		uatMerge("fix/OTACUPYR-1-retry-UAT", "m3", 3),
		// A merge into the other required environment counts too.
		release.Merge{Env: "UAT2", Branch: "feature/OTACUPYR-1-V2-UAT2", Date: day(2), SHA: "m4", Parents: []string{"m4^1", "m4^2"}},
		// A merge into a non-required environment is never compared.
		release.Merge{Env: "INT", Branch: "feature/OTACUPYR-1-INT", Date: day(1), SHA: "m5", Parents: []string{"m5^1", "m5^2"}},
	)

	want := release.BaseCheck{Status: release.BaseDiffers, Total: 6, Unmatched: 2}
	if got := storyByKey(t, board, "OTACUPYR-1").Base; got != want {
		t.Fatalf("Base = %+v, want %+v", got, want)
	}
	if len(g.calls) != 3 {
		t.Errorf("calls = %v, want exactly the three comparable merges", g.calls)
	}
}

func TestCompareBasesLeavesNonCandidatesUntouched(t *testing.T) {
	g := &fakeGit{}
	opts := baseOptions()
	opts.ReleaseBranch = "Release/Noviembre2026"
	facts := factsWith(
		[]release.Merge{
			release.Merge{Env: "INT", Branch: "feature/OTACUPYR-1-INT", Date: day(1), SHA: "a", Parents: []string{"a^1", "a^2"}},
			uatMerge("feature/OTACUPYR-2-UAT", "b", 2),
			uatMerge("feature/OTACUPYR-3-UAT", "c", 2),
			uatMerge("feature/plain-UAT", "d", 2),
		},
		[]release.Merge{merge("", "feature/OTACUPYR-2", 1, day(3))},
		[]release.Merge{merge("", "feature/OTACUPYR-3", 2, day(3))},
	)
	facts.RemoteBranches = []string{"feature/OTACUPYR-1", "feature/OTACUPYR-2", "feature/OTACUPYR-3", "feature/plain"}
	board := release.Classify(facts, opts)

	release.CompareBases(context.Background(), g, "/repo", &board, facts, opts)

	if len(board.Stories) != 4 {
		t.Fatalf("stories = %v, want four", keysOf(board.Stories))
	}
	for _, story := range board.Stories {
		if story.State == release.StateCandidate {
			t.Errorf("%s is a candidate; the fixture wants none", story.Key)
		}
		if story.Base != (release.BaseCheck{}) {
			t.Errorf("%s Base = %+v, want the zero value (not checked)", story.Key, story.Base)
		}
	}
	if len(g.calls) != 0 {
		t.Errorf("calls = %v, want no git call", g.calls)
	}
}
