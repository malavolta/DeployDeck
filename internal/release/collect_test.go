package release_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/malavolta/DeployDeck/internal/git"
	"github.com/malavolta/DeployDeck/internal/release"
)

// fakeGit is a hand-written release.GitReader: canned answers keyed by the
// exact arguments, plus a record of every call.
type fakeGit struct {
	remotes     []string
	remotesErr  error
	firstParent map[string][]git.Commit
	reachable   map[string][]git.Commit
	cherry      map[string]map[string]byte
	cherryErr   map[string]error
	count       map[string]int
	countErr    map[string]error
	calls       []string
}

func (f *fakeGit) FirstParentMerges(_ context.Context, _, rev string, since time.Time) ([]git.Commit, error) {
	stamp := "zero"
	if !since.IsZero() {
		stamp = since.Format(time.RFC3339)
	}
	f.calls = append(f.calls, fmt.Sprintf("first-parent %s since=%s", rev, stamp))
	return f.firstParent[rev], nil
}

func (f *fakeGit) ReachableMerges(_ context.Context, _, rev string) ([]git.Commit, error) {
	f.calls = append(f.calls, "reachable "+rev)
	return f.reachable[rev], nil
}

func (f *fakeGit) CherryLimited(_ context.Context, _, upstream, head, limit string) (map[string]byte, error) {
	key := upstream + " " + head + " " + limit
	f.calls = append(f.calls, "cherry "+key)
	if err := f.cherryErr[key]; err != nil {
		return nil, err
	}
	return f.cherry[key], nil
}

func (f *fakeGit) CountNonMergeCommits(_ context.Context, _, rev string) (int, error) {
	f.calls = append(f.calls, "count "+rev)
	if err := f.countErr[rev]; err != nil {
		return 0, err
	}
	return f.count[rev], nil
}

func (f *fakeGit) RemoteBranchNames(_ context.Context, _ string) ([]string, error) {
	f.calls = append(f.calls, "remote-branches")
	return f.remotes, f.remotesErr
}

func (f *fakeGit) called(call string) bool {
	for _, c := range f.calls {
		if c == call {
			return true
		}
	}
	return false
}

func commit(sha, subject string, date time.Time, parents ...string) git.Commit {
	return git.Commit{SHA: sha, Subject: subject, Date: date, Parents: parents}
}

func branchesOf(merges []release.Merge) []string {
	var branches []string
	for _, m := range merges {
		branches = append(branches, m.Branch)
	}
	return branches
}

func collectOptions() release.Options {
	return release.Options{
		Environments:      []string{"INT", "UAT"},
		Production:        "main",
		ReleasePattern:    "Release/*",
		CandidateRequires: []string{"UAT"},
		TicketPatterns:    []string{`PROYECTO-?[0-9]+`},
		Now:               testNow,
	}
}

func TestCollectFiltersIgnoredSourcesAndMapsMerges(t *testing.T) {
	since := day(0)
	opts := collectOptions()
	opts.Since = since
	g := &fakeGit{
		remotes: []string{"main", "INT", "UAT", "feature/PROYECTO-1"},
		firstParent: map[string][]git.Commit{
			"origin/INT": {
				commit("i1", "Merge pull request #926 from acme-salesforce/refactor/PROYECTO-2371-INT", day(5), "p1", "p2"),
				commit("i2", "Merge branch 'main' into INT", day(4), "p1", "p2"),
				commit("i3", "Merge remote-tracking branch 'origin/UAT' into INT", day(3), "p1", "p2"),
				commit("i4", "Merge pull request #900 from acme-salesforce/Release/Octubre2026", day(2), "p1", "p2"),
				commit("i5", "Merge tag 'v1' into INT", day(1), "p1", "p2"),
			},
			"origin/UAT": {
				commit("u1", "Merge branch 'feature/PROYECTO-1-UAT' of https://github.com/acme/repo into UAT", day(6), "p3", "p4"),
				commit("u2", "Merge branch 'INT' into UAT", day(2), "p3", "p4"),
			},
		},
		reachable: map[string][]git.Commit{
			"origin/main": {
				commit("m1", "Merge pull request #800 from acme-salesforce/Release/Octubre2026", day(-1), "p5", "p6"),
				commit("m2", "Merge pull request #700 from acme-salesforce/feature/PROYECTO-9", day(-20), "p5", "p6"),
				commit("m3", "Merge branch 'UAT' into main", day(-30), "p5", "p6"),
			},
		},
	}

	facts, err := release.Collect(context.Background(), g, "/repo", opts)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}

	wantEnv := []release.Merge{
		{Env: "INT", Branch: "refactor/PROYECTO-2371-INT", PR: 926, Date: day(5), SHA: "i1", Parents: []string{"p1", "p2"}},
		{Env: "UAT", Branch: "feature/PROYECTO-1-UAT", PR: 0, Date: day(6), SHA: "u1", Parents: []string{"p3", "p4"}},
	}
	if !reflect.DeepEqual(facts.EnvMerges, wantEnv) {
		t.Errorf("EnvMerges = %+v\nwant %+v", facts.EnvMerges, wantEnv)
	}
	wantProduction := []release.Merge{
		{Env: "", Branch: "feature/PROYECTO-9", PR: 700, Date: day(-20), SHA: "m2", Parents: []string{"p5", "p6"}},
	}
	if !reflect.DeepEqual(facts.ProductionMerges, wantProduction) {
		t.Errorf("ProductionMerges = %+v\nwant %+v", facts.ProductionMerges, wantProduction)
	}
	if facts.ReleaseMerges != nil {
		t.Errorf("ReleaseMerges = %+v, want nil without ReleaseBranch", facts.ReleaseMerges)
	}
	if !reflect.DeepEqual(facts.RemoteBranches, g.remotes) {
		t.Errorf("RemoteBranches = %v, want %v", facts.RemoteBranches, g.remotes)
	}

	// Environment facts are limited to the window; production is whole history.
	stamp := since.Format(time.RFC3339)
	for _, call := range []string{
		"first-parent origin/INT since=" + stamp,
		"first-parent origin/UAT since=" + stamp,
		"reachable origin/main",
	} {
		if !g.called(call) {
			t.Errorf("missing git call %q; calls = %v", call, g.calls)
		}
	}
	if len(g.calls) == 0 || g.calls[0] != "remote-branches" {
		t.Errorf("first call = %v, want remote-branches", g.calls)
	}
}

func TestCollectExplicitSince(t *testing.T) {
	since := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	opts := collectOptions()
	opts.Since = since
	g := &fakeGit{
		remotes: []string{"main", "INT", "UAT"},
		// Releases in production must not move an explicit window.
		firstParent: map[string][]git.Commit{
			"origin/main": {
				commit("r1", "Merge pull request #2 from acme/Release/B", day(10), "a", "b"),
				commit("r2", "Merge pull request #1 from acme/Release/A", day(1), "a", "b"),
			},
		},
	}

	facts, err := release.Collect(context.Background(), g, "/repo", opts)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}

	want := release.Window{Start: since, Explicit: true}
	if facts.Window != want {
		t.Fatalf("Window = %+v, want %+v", facts.Window, want)
	}
}

func TestCollectAutomaticWindowStartsAtPreviousRelease(t *testing.T) {
	previous := day(0)
	g := &fakeGit{
		remotes: []string{"main", "INT", "UAT"},
		firstParent: map[string][]git.Commit{
			"origin/main": {
				commit("h1", "Merge pull request #990 from acme/hotfix/PROYECTO-7", day(33), "a", "b"),
				// The last release went in through two merges: one release.
				commit("r1", "Merge branch 'Release/Noviembre2026' into main", day(31), "a", "b"),
				commit("r2", "Merge pull request #950 from acme/Release/Noviembre2026", day(30), "a", "b"),
				commit("h2", "Merge pull request #940 from acme/hotfix/PROYECTO-6", day(12), "a", "b"),
				commit("r3", "Merge pull request #900 from acme/Release/Octubre2026", previous, "a", "b"),
				commit("r4", "Merge pull request #890 from acme/Release/Octubre2026", day(-1), "a", "b"),
				commit("r5", "Merge pull request #800 from acme/Release/Septiembre2026", day(-30), "a", "b"),
			},
		},
	}

	facts, err := release.Collect(context.Background(), g, "/repo", collectOptions())
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}

	want := release.Window{Start: previous, PreviousRelease: "Release/Octubre2026"}
	if facts.Window != want {
		t.Fatalf("Window = %+v, want %+v", facts.Window, want)
	}
	if !g.called("first-parent origin/main since=zero") {
		t.Errorf("production first-parent merges were not read without a bound; calls = %v", g.calls)
	}
	if !g.called("first-parent origin/UAT since=" + previous.Format(time.RFC3339)) {
		t.Errorf("environment facts were not limited to the window start; calls = %v", g.calls)
	}
}

func TestCollectAutomaticWindowFallsBackTo60Days(t *testing.T) {
	tests := []struct {
		name    string
		commits []git.Commit
	}{
		{name: "no release", commits: []git.Commit{
			commit("h1", "Merge pull request #990 from acme/hotfix/PROYECTO-7", day(33), "a", "b"),
		}},
		{name: "no merges at all", commits: nil},
		{name: "a single release, merged twice", commits: []git.Commit{
			commit("r1", "Merge branch 'Release/Noviembre2026' into main", day(31), "a", "b"),
			commit("r2", "Merge pull request #950 from acme/Release/Noviembre2026", day(30), "a", "b"),
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := &fakeGit{
				remotes:     []string{"main", "INT", "UAT"},
				firstParent: map[string][]git.Commit{"origin/main": tt.commits},
			}

			facts, err := release.Collect(context.Background(), g, "/repo", collectOptions())
			if err != nil {
				t.Fatalf("Collect: %v", err)
			}

			want := release.Window{Start: testNow.AddDate(0, 0, -60)}
			if facts.Window != want {
				t.Fatalf("Window = %+v, want %+v", facts.Window, want)
			}
		})
	}
}

func TestCollectBranchNotFound(t *testing.T) {
	tests := []struct {
		name    string
		remotes []string
		release string
		want    string
	}{
		{name: "production", remotes: []string{"INT", "UAT"}, want: "branch origin/main not found"},
		{name: "environment", remotes: []string{"main", "INT"}, want: "branch origin/UAT not found"},
		{name: "release", remotes: []string{"main", "INT", "UAT"}, release: "Release/Noviembre2026", want: "branch origin/Release/Noviembre2026 not found"},
		{name: "case-sensitive match", remotes: []string{"main", "INT", "uat"}, want: "branch origin/UAT not found"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := collectOptions()
			opts.ReleaseBranch = tt.release
			g := &fakeGit{remotes: tt.remotes}

			_, err := release.Collect(context.Background(), g, "/repo", opts)

			if err == nil || err.Error() != tt.want {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
			if !reflect.DeepEqual(g.calls, []string{"remote-branches"}) {
				t.Errorf("calls = %v, want only remote-branches", g.calls)
			}
		})
	}
}

func TestCollectReturnsRemoteBranchError(t *testing.T) {
	boom := errors.New("git: not a repository")
	g := &fakeGit{remotesErr: boom}

	_, err := release.Collect(context.Background(), g, "/repo", collectOptions())

	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want %v", err, boom)
	}
}

func TestCollectReleaseMergesUseTheExactRange(t *testing.T) {
	const releaseRange = "origin/main..origin/Release/Noviembre2026"
	opts := collectOptions()
	opts.ReleaseBranch = "Release/Noviembre2026"
	g := &fakeGit{
		remotes: []string{"main", "INT", "UAT", "Release/Noviembre2026"},
		firstParent: map[string][]git.Commit{
			releaseRange: {
				commit("x1", "Merge pull request #960 from acme/feature/PROYECTO-2", day(20), "a", "b"),
				commit("x2", "Merge branch 'main' into Release/Noviembre2026", day(19), "a", "b"),
				commit("x3", "Merge branch 'UAT' into Release/Noviembre2026", day(18), "a", "b"),
			},
		},
	}

	facts, err := release.Collect(context.Background(), g, "/repo", opts)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}

	if !reflect.DeepEqual(branchesOf(facts.ReleaseMerges), []string{"feature/PROYECTO-2"}) {
		t.Errorf("ReleaseMerges = %+v, want only feature/PROYECTO-2", facts.ReleaseMerges)
	}
	if facts.ReleaseMerges[0].Env != "" || facts.ReleaseMerges[0].PR != 960 {
		t.Errorf("ReleaseMerges[0] = %+v, want Env \"\" and PR 960", facts.ReleaseMerges[0])
	}
	// The release range is read whole, not limited to the window.
	if !g.called("first-parent " + releaseRange + " since=zero") {
		t.Errorf("release range was not requested as %q; calls = %v", releaseRange, g.calls)
	}
}

func TestCollectWithoutReleaseBranchNeverReadsARange(t *testing.T) {
	g := &fakeGit{remotes: []string{"main", "INT", "UAT"}}

	if _, err := release.Collect(context.Background(), g, "/repo", collectOptions()); err != nil {
		t.Fatalf("Collect: %v", err)
	}

	want := []string{
		"remote-branches",
		"first-parent origin/main since=zero",
		"first-parent origin/INT since=" + testNow.AddDate(0, 0, -60).Format(time.RFC3339),
		"first-parent origin/UAT since=" + testNow.AddDate(0, 0, -60).Format(time.RFC3339),
		"reachable origin/main",
	}
	if !reflect.DeepEqual(g.calls, want) {
		t.Fatalf("calls = %v\nwant    %v", g.calls, want)
	}
}
