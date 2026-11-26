package main

import (
	"bytes"
	"os"
	osexec "os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// releaseConfigBody is the smallest deploydeck.yaml the board needs: the
// pipeline branches and the ticket patterns. The effective environments are
// derived from it: [INT, UAT].
const releaseConfigBody = `branches:
  integration: INT
  uat: UAT
  production: main
ticketPatterns:
  - "PROJ-?[0-9]+"
`

func writeReleaseConfig(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "deploydeck.yaml"), []byte(body), 0o644); err != nil {
		t.Fatalf("writing config: %v", err)
	}
}

// releaseGit runs one git command in dir with every commit dated stamp,
// isolated from the user's and the system's git configuration.
func releaseGit(t *testing.T, dir string, stamp time.Time, args ...string) string {
	t.Helper()
	cmd := osexec.Command("git", args...)
	cmd.Dir = dir
	date := stamp.Format(time.RFC3339)
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_SYSTEM="+os.DevNull,
		"GIT_AUTHOR_DATE="+date,
		"GIT_COMMITTER_DATE="+date,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// newReleaseRepo builds a real repository whose history, dated stamp, is:
//
//   - PROJ-1: feature/PROJ-1 (base, from main) cherry-picked into
//     feature/PROJ-1-INT (PR #11 into INT) and feature/PROJ-1-UAT (PR #12
//     into UAT) -> candidate, base equal to UAT.
//   - PROJ-2: feature/PROJ-2-INT merged into INT without a PR -> in progress.
//   - PROJ-3: feature/PROJ-3 merged (PR #13) into Release/Next only.
//
// Remote-tracking refs are published without a remote, and the directory
// carries releaseConfigBody. The repository never fetched.
func newReleaseRepo(t *testing.T, stamp time.Time) string {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test: builds a real git repository")
	}
	if _, err := osexec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}

	dir := t.TempDir()
	git := func(args ...string) { t.Helper(); releaseGit(t, dir, stamp, args...) }
	commit := func(name, message string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(message+"\n"), 0o644); err != nil {
			t.Fatalf("writing %s: %v", name, err)
		}
		git("add", name)
		git("commit", "-m", message)
	}

	git("init", "-b", "main")
	git("config", "user.name", "Release Board")
	git("config", "user.email", "release-board@example.com")
	git("config", "commit.gpgsign", "false")
	commit("root.txt", "root")

	// The environments diverge from main, as in the real repository.
	git("checkout", "-b", "INT", "main")
	commit("int.txt", "int only")
	git("checkout", "-b", "UAT", "main")
	commit("uat.txt", "uat only")

	git("checkout", "-b", "feature/PROJ-1", "main")
	commit("one.txt", "PROJ-1 work")
	git("checkout", "-b", "feature/PROJ-1-INT", "INT")
	git("cherry-pick", "feature/PROJ-1")
	git("checkout", "INT")
	git("merge", "--no-ff", "-m", "Merge pull request #11 from acme/feature/PROJ-1-INT", "feature/PROJ-1-INT")
	git("checkout", "-b", "feature/PROJ-1-UAT", "UAT")
	git("cherry-pick", "feature/PROJ-1")
	git("checkout", "UAT")
	git("merge", "--no-ff", "-m", "Merge pull request #12 from acme/feature/PROJ-1-UAT", "feature/PROJ-1-UAT")

	git("checkout", "-b", "feature/PROJ-2-INT", "INT")
	commit("two.txt", "PROJ-2 work")
	git("checkout", "INT")
	git("merge", "--no-ff", "-m", "Merge branch 'feature/PROJ-2-INT' into INT", "feature/PROJ-2-INT")

	git("checkout", "-b", "feature/PROJ-3", "main")
	commit("three.txt", "PROJ-3 work")
	git("checkout", "-b", "Release/Next", "main")
	git("merge", "--no-ff", "-m", "Merge pull request #13 from acme/feature/PROJ-3", "feature/PROJ-3")

	git("checkout", "main")
	for _, name := range []string{"main", "INT", "UAT", "Release/Next", "feature/PROJ-1"} {
		git("update-ref", "refs/remotes/origin/"+name, name)
	}

	writeReleaseConfig(t, dir, releaseConfigBody)
	return dir
}

// recentStamp is noon, local time, two days ago: inside every automatic
// window of a command that runs with the real clock.
func recentStamp() time.Time {
	day := time.Now().AddDate(0, 0, -2)
	return time.Date(day.Year(), day.Month(), day.Day(), 12, 0, 0, 0, time.Local)
}

// repoState captures what a read-only command must leave untouched: the
// working-tree entries, every ref, and whether the repository ever fetched.
func repoState(t *testing.T, dir string) string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("reading %s: %v", dir, err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)

	_, fetchErr := os.Stat(filepath.Join(dir, ".git", "FETCH_HEAD"))
	fetched := "never fetched"
	if fetchErr == nil {
		fetched = "fetched"
	}
	refs := releaseGit(t, dir, time.Now(), "for-each-ref", "--format=%(refname) %(objectname)")
	return strings.Join(names, ",") + "\n" + fetched + "\n" + refs
}

// executeRelease runs `deploydeck <args>` through the root command from dir
// and returns stdout and the command's error.
func executeRelease(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	t.Chdir(dir)

	var stdout, stderr bytes.Buffer
	cmd := newRootCmd(Deps{})
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return stdout.String(), err
}

// assertReleaseFailure checks the exact error text, the exit code and that
// no board reached stdout.
func assertReleaseFailure(t *testing.T, stdout string, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected the error %q, got none; stdout:\n%s", want, stdout)
	}
	if err.Error() != want {
		t.Errorf("error = %q, want %q", err.Error(), want)
	}
	if code := exitCodeFor(err); code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	if stdout != "" {
		t.Errorf("a failing command must write nothing to stdout, got:\n%s", stdout)
	}
}

// --- registration ------------------------------------------------------------

func TestReleaseStatusCmd_Registered(t *testing.T) {
	root := newRootCmd(Deps{})
	statusCmd, _, err := root.Find([]string{"release", "status"})
	if err != nil {
		t.Fatalf("expected root to register `release status`, got: %v", err)
	}
	if statusCmd.Name() != "status" || statusCmd.Parent().Name() != "release" {
		t.Fatalf("expected the release status subcommand, got %q", statusCmd.CommandPath())
	}
	for _, flag := range []string{"since", "release", "all"} {
		if statusCmd.Flags().Lookup(flag) == nil {
			t.Errorf("`release status` should define --%s", flag)
		}
	}
}

func TestReleaseStatusCmd_RejectsTwoTickets(t *testing.T) {
	dir := t.TempDir()
	writeReleaseConfig(t, dir, releaseConfigBody)

	stdout, err := executeRelease(t, dir, "release", "status", "PROJ-1", "PROJ-2")
	if err == nil {
		t.Fatal("`release status` takes at most one TICKET")
	}
	if stdout != "" {
		t.Errorf("a failing command must write nothing to stdout, got:\n%s", stdout)
	}
}

// --- board and detail, end to end --------------------------------------------

func TestReleaseStatusCmd_Board(t *testing.T) {
	dir := newReleaseRepo(t, recentStamp())
	before := repoState(t, dir)

	stdout, err := executeRelease(t, dir, "release", "status")
	if err != nil {
		t.Fatalf("release status should succeed, got: %v", err)
	}

	for _, want := range []string{
		"Tablero de release\nVentana: desde ",
		" (sin release anterior: 60 días)\nÚltimo fetch: desconocido\n\n",
		"CANDIDATAS (1)\n  HISTORIA  INT  UAT  MAIN  RAMA\n  PROJ-1    ✔    ✔    ·     feature/PROJ-1\n",
		"EN CURSO (1)\n  HISTORIA  INT  UAT  MAIN  RAMA\n  PROJ-2    ✔    ·    ·     feature/PROJ-2  falta UAT\n",
		"\nResumen: 1 candidatas · 1 en curso · 0 en release · 0 sin ticket · 0 en main\n",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("board is missing %q:\n%s", want, stdout)
		}
	}

	if after := repoState(t, dir); after != before {
		t.Errorf("release status must be read-only\n--- before ---\n%s\n--- after ---\n%s", before, after)
	}
}

func TestReleaseStatusCmd_Detail(t *testing.T) {
	stamp := recentStamp()
	dir := newReleaseRepo(t, stamp)
	date := stamp.Format("2006-01-02")

	// The TICKET argument is normalized: lower case, no dash.
	stdout, err := executeRelease(t, dir, "release", "status", "proj1")
	if err != nil {
		t.Fatalf("release status proj1 should succeed, got: %v", err)
	}

	want := "PROJ-1\n" +
		"   INT   MERGEADO  #11  " + date + "  feature/PROJ-1-INT\n" +
		"   UAT   MERGEADO  #12  " + date + "  feature/PROJ-1-UAT\n" +
		"   MAIN  NO ESTÁ\n" +
		"CANDIDATA A RELEASE — NO ESTÁ EN MAIN\n"
	assertRendered(t, stdout, want)
}

func TestReleaseStatusCmd_SinceFlag(t *testing.T) {
	dir := newReleaseRepo(t, recentStamp())

	stdout, err := executeRelease(t, dir, "release", "status", "--since", "1d")
	if err != nil {
		t.Fatalf("release status --since 1d should succeed, got: %v", err)
	}
	// Every merge is two days old: outside a one-day window.
	if !strings.Contains(stdout, " (--since 1d)\n") || !strings.HasSuffix(stdout, "\n\nNo hay historias en la ventana.\n") {
		t.Errorf("expected the empty board of a --since 1d window, got:\n%s", stdout)
	}
}

// TestRunReleaseStatus_FixedClock pins the whole board with a fixed clock:
// the release.window origin and the fetch time read from FETCH_HEAD.
func TestRunReleaseStatus_FixedClock(t *testing.T) {
	dir := newReleaseRepo(t, localDay(2026, time.November, 23))
	writeReleaseConfig(t, dir, releaseConfigBody+"release:\n  window: 6w\n")

	fetched := time.Date(2026, time.November, 26, 11, 30, 0, 0, time.Local)
	fetchHead := filepath.Join(dir, ".git", "FETCH_HEAD")
	if err := os.WriteFile(fetchHead, nil, 0o644); err != nil {
		t.Fatalf("writing FETCH_HEAD: %v", err)
	}
	if err := os.Chtimes(fetchHead, fetched, fetched); err != nil {
		t.Fatalf("dating FETCH_HEAD: %v", err)
	}
	now := localDay(2026, time.November, 26)

	t.Run("board", func(t *testing.T) {
		var buf bytes.Buffer
		if err := runReleaseStatus(&buf, dir, releaseStatusArgs{}, now); err != nil {
			t.Fatalf("runReleaseStatus: %v", err)
		}
		want := `Tablero de release
Ventana: desde 2026-10-15 (release.window 6w)
Último fetch: 2026-11-26 11:30

CANDIDATAS (1)
  HISTORIA  INT  UAT  MAIN  RAMA
  PROJ-1    ✔    ✔    ·     feature/PROJ-1

EN CURSO (1)
  HISTORIA  INT  UAT  MAIN  RAMA
  PROJ-2    ✔    ·    ·     feature/PROJ-2  falta UAT

Resumen: 1 candidatas · 1 en curso · 0 en release · 0 sin ticket · 0 en main
`
		assertRendered(t, buf.String(), want)
	})

	t.Run("--since wins over release.window", func(t *testing.T) {
		var buf bytes.Buffer
		if err := runReleaseStatus(&buf, dir, releaseStatusArgs{Since: "2026-11-25"}, now); err != nil {
			t.Fatalf("runReleaseStatus: %v", err)
		}
		want := `Tablero de release
Ventana: desde 2026-11-25 (--since 2026-11-25)
Último fetch: 2026-11-26 11:30

No hay historias en la ventana.
`
		assertRendered(t, buf.String(), want)
	})

	t.Run("--release and --all", func(t *testing.T) {
		var buf bytes.Buffer
		args := releaseStatusArgs{Release: "Release/Next", All: true}
		if err := runReleaseStatus(&buf, dir, args, now); err != nil {
			t.Fatalf("runReleaseStatus: %v", err)
		}
		want := `Tablero de release
Ventana: desde 2026-10-15 (release.window 6w)
Último fetch: 2026-11-26 11:30
Rama de release: Release/Next

CANDIDATAS (1)
  HISTORIA  INT  UAT  RELEASE  MAIN  RAMA
  PROJ-1    ✔    ✔    ·        ·     feature/PROJ-1

EN CURSO (1)
  HISTORIA  INT  UAT  RELEASE  MAIN  RAMA
  PROJ-2    ✔    ·    ·        ·     feature/PROJ-2  falta UAT

EN RELEASE (1)
  HISTORIA  INT  UAT  RELEASE  MAIN  RAMA
  PROJ-3    ·    ·    ✔        ·     feature/PROJ-3

Resumen: 1 candidatas · 1 en curso · 1 en release · 0 sin ticket · 0 en main
`
		assertRendered(t, buf.String(), want)
	})

	t.Run("detail with --release", func(t *testing.T) {
		var buf bytes.Buffer
		args := releaseStatusArgs{Ticket: "PROJ-3", Release: "Release/Next"}
		if err := runReleaseStatus(&buf, dir, args, now); err != nil {
			t.Fatalf("runReleaseStatus: %v", err)
		}
		want := `PROJ-3
   INT      —
   UAT      —
   RELEASE  MERGEADO
   MAIN     NO ESTÁ
EN RELEASE — Release/Next
`
		assertRendered(t, buf.String(), want)
	})
}

// --- promotion branches (S6b) ------------------------------------------------

// newPromotionRepo builds a real repository where PROJ-4 reaches INT (PR #8)
// and UAT (PR #9) through DeployDeck's own promotion branches,
// deploy/PROJ-4-to-INT and deploy/PROJ-4-to-UAT, whose commits are
// cherry-picked with -x from the base branch PROJ-4-feature. The
// configuration states the default branchFormat.
func newPromotionRepo(t *testing.T, stamp time.Time) string {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test: builds a real git repository")
	}
	if _, err := osexec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}

	dir := t.TempDir()
	git := func(args ...string) { t.Helper(); releaseGit(t, dir, stamp, args...) }
	commit := func(name, message string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(message+"\n"), 0o644); err != nil {
			t.Fatalf("writing %s: %v", name, err)
		}
		git("add", name)
		git("commit", "-m", message)
	}

	git("init", "-b", "main")
	git("config", "user.name", "Release Board")
	git("config", "user.email", "release-board@example.com")
	git("config", "commit.gpgsign", "false")
	commit("root.txt", "root")

	git("checkout", "-b", "INT", "main")
	commit("int.txt", "int only")
	git("checkout", "-b", "UAT", "main")
	commit("uat.txt", "uat only")

	git("checkout", "-b", "PROJ-4-feature", "main")
	commit("four-a.txt", "PROJ-4 work a")
	commit("four-b.txt", "PROJ-4 work b")

	git("checkout", "-b", "deploy/PROJ-4-to-INT", "INT")
	git("cherry-pick", "-x", "main..PROJ-4-feature")
	git("checkout", "INT")
	git("merge", "--no-ff", "-m", "Merge pull request #8 from acme/deploy/PROJ-4-to-INT", "deploy/PROJ-4-to-INT")

	git("checkout", "-b", "deploy/PROJ-4-to-UAT", "UAT")
	git("cherry-pick", "-x", "main..PROJ-4-feature")
	git("checkout", "UAT")
	git("merge", "--no-ff", "-m", "Merge pull request #9 from acme/deploy/PROJ-4-to-UAT", "deploy/PROJ-4-to-UAT")

	git("checkout", "main")
	for _, name := range []string{"main", "INT", "UAT", "PROJ-4-feature", "deploy/PROJ-4-to-INT", "deploy/PROJ-4-to-UAT"} {
		git("update-ref", "refs/remotes/origin/"+name, name)
	}

	writeReleaseConfig(t, dir, releaseConfigBody+"branchFormat: \"deploy/{{ticket}}-to-{{target}}\"\n")
	return dir
}

func TestReleaseStatusCmd_PromotionBranchBoard(t *testing.T) {
	dir := newPromotionRepo(t, recentStamp())

	stdout, err := executeRelease(t, dir, "release", "status")
	if err != nil {
		t.Fatalf("release status should succeed, got: %v", err)
	}

	// RAMA is the base branch, and the row carries no annotation at all.
	want := "CANDIDATAS (1)\n  HISTORIA  INT  UAT  MAIN  RAMA\n  PROJ-4    ✔    ✔    ·     PROJ-4-feature\n\n" +
		"Resumen: 1 candidatas · 0 en curso · 0 en release · 0 sin ticket · 0 en main\n"
	if !strings.HasSuffix(stdout, want) {
		t.Errorf("board should end with %q:\n%s", want, stdout)
	}
	if strings.Contains(stdout, "sin rama base") {
		t.Errorf("the base branch exists, the board must not say `sin rama base`:\n%s", stdout)
	}
}

func TestReleaseStatusCmd_PromotionBranchDetail(t *testing.T) {
	stamp := recentStamp()
	dir := newPromotionRepo(t, stamp)
	date := stamp.Format("2006-01-02")

	stdout, err := executeRelease(t, dir, "release", "status", "PROJ-4")
	if err != nil {
		t.Fatalf("release status PROJ-4 should succeed, got: %v", err)
	}

	// S9 prints the source branch of each merge: the promotion branches.
	want := "PROJ-4\n" +
		"   INT   MERGEADO  #8  " + date + "  deploy/PROJ-4-to-INT\n" +
		"   UAT   MERGEADO  #9  " + date + "  deploy/PROJ-4-to-UAT\n" +
		"   MAIN  NO ESTÁ\n" +
		"CANDIDATA A RELEASE — NO ESTÁ EN MAIN\n"
	assertRendered(t, stdout, want)
}

// --- errors (S4, S5, S9) -----------------------------------------------------

func TestReleaseStatusCmd_InvalidSince(t *testing.T) {
	dir := t.TempDir()
	writeReleaseConfig(t, dir, releaseConfigBody)

	for _, value := range []string{"0d", "abc", "2026-13-40"} {
		stdout, err := executeRelease(t, dir, "release", "status", "--since", value)
		assertReleaseFailure(t, stdout, err, `release status: invalid --since "`+value+`" (use Nd, Nw, Nm or YYYY-MM-DD)`)
	}
}

func TestReleaseStatusCmd_NoProductionBranch(t *testing.T) {
	dir := t.TempDir()
	writeReleaseConfig(t, dir, "branches:\n  integration: INT\n  uat: UAT\nticketPatterns:\n  - \"PROJ-?[0-9]+\"\n")

	stdout, err := executeRelease(t, dir, "release", "status")
	assertReleaseFailure(t, stdout, err, "release status: branches.production is not configured")
}

func TestReleaseStatusCmd_NoEnvironmentBranches(t *testing.T) {
	dir := t.TempDir()
	writeReleaseConfig(t, dir, "branches:\n  production: main\nticketPatterns:\n  - \"PROJ-?[0-9]+\"\n")

	stdout, err := executeRelease(t, dir, "release", "status")
	assertReleaseFailure(t, stdout, err, "release status: no environment branches configured")
}

func TestReleaseStatusCmd_InvalidConfigWindow(t *testing.T) {
	dir := t.TempDir()
	writeReleaseConfig(t, dir, releaseConfigBody+"release:\n  window: soon\n")

	stdout, err := executeRelease(t, dir, "release", "status")
	assertReleaseFailure(t, stdout, err, `release status: config: release.window "soon" is invalid (use Nd, Nw, Nm or YYYY-MM-DD)`)
}

func TestReleaseStatusCmd_MissingConfig(t *testing.T) {
	dir := t.TempDir() // no deploydeck.yaml

	stdout, err := executeRelease(t, dir, "release", "status")
	if err == nil || !strings.HasPrefix(err.Error(), "release status: config: reading ") {
		t.Fatalf("expected a prefixed config error, got: %v", err)
	}
	if stdout != "" {
		t.Errorf("a failing command must write nothing to stdout, got:\n%s", stdout)
	}
}

func TestReleaseStatusCmd_EnvironmentBranchNotOnOrigin(t *testing.T) {
	dir := newReleaseRepo(t, recentStamp())
	// QA is configured (and sorted between integration and uat) but origin
	// has no such branch.
	writeReleaseConfig(t, dir, strings.Replace(releaseConfigBody, "  uat: UAT\n", "  uat: UAT\n  qa: QA\n", 1))

	stdout, err := executeRelease(t, dir, "release", "status")
	assertReleaseFailure(t, stdout, err, "release status: branch origin/QA not found")
}

func TestReleaseStatusCmd_ReleaseBranchNotOnOrigin(t *testing.T) {
	dir := newReleaseRepo(t, recentStamp())

	stdout, err := executeRelease(t, dir, "release", "status", "--release", "Release/Nope")
	assertReleaseFailure(t, stdout, err, "release status: branch origin/Release/Nope not found")
}

func TestReleaseStatusCmd_UnknownTicket(t *testing.T) {
	dir := newReleaseRepo(t, recentStamp())

	stdout, err := executeRelease(t, dir, "release", "status", "proj-999")
	assertReleaseFailure(t, stdout, err, "release status: no data for PROJ-999 in the window")
}
