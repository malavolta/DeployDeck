package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/malavolta/DeployDeck/internal/config"
	"github.com/malavolta/DeployDeck/internal/exec"
	"github.com/malavolta/DeployDeck/internal/git"
	"github.com/malavolta/DeployDeck/internal/prereq"
	"github.com/malavolta/DeployDeck/internal/salesforce"
)

// doctorFixture builds the checker of `doctor` over fake tools: every check
// passing, or, with blocked, git missing and no configuration.
func doctorFixture(t *testing.T, blocked bool) (deps Deps, root, lockPath string) {
	t.Helper()
	root = t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte(".deploydeck/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	lockPath = filepath.Join(t.TempDir(), "lock")

	return Deps{NewChecker: func(string) (*prereq.Checker, error) {
		gitRunner, sfRunner := exec.NewFakeRunner(), exec.NewFakeRunner()
		sfRunner.When("sf", []string{"--version"}, exec.CommandResult{Stdout: []byte(healthySFVersion)})
		sfRunner.When("sf", []string{"org", "list", "--json"}, exec.CommandResult{Stdout: []byte(`{"status":0,"result":{}}`)})
		cfg := config.Config{}
		if blocked {
			sfRunner.When("sf", []string{"plugins", "--json"}, exec.CommandResult{Stdout: []byte(`[]`)})
		} else {
			cfg = baselineConfig()
			sfRunner.When("sf", []string{"plugins", "--json"}, exec.CommandResult{Stdout: []byte(pluginsJSON("5.35.0"))})
			gitRunner.When("git", []string{"--version"}, exec.CommandResult{Stdout: []byte("git version 2.43.0\n")})
			gitRunner.When("git", []string{"rev-parse", "--show-toplevel"}, exec.CommandResult{Stdout: []byte(root + "\n")})
			gitRunner.When("git", []string{"remote", "get-url", "origin"}, exec.CommandResult{Stdout: []byte("git@example.com:org/repo.git\n")})
			gitRunner.When("git", []string{"status", "--porcelain"}, exec.CommandResult{})
			gitRunner.When("git", []string{"config", "--get", "commit.gpgsign"}, exec.CommandResult{ExitCode: 1})
		}
		return &prereq.Checker{
			GitRoot:       root,
			ArtifactsRoot: root,
			Git:           git.New(gitRunner),
			SF:            salesforce.New(sfRunner),
			Config:        cfg,
			Lock:          prereq.NewLock(lockPath, prereq.LockInfo{PID: 1, PName: "deploydeck"}, fakeAliveProber{}),
		}, nil
	}}, root, lockPath
}

func runDoctor(t *testing.T, deps Deps, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	var out, errOut bytes.Buffer
	root := newRootCmd(deps)
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetArgs(append([]string{"doctor"}, args...))
	err = root.Execute()
	return out.String(), errOut.String(), err
}

// humanChecks is the text `doctor` has always printed for checks.
func humanChecks(checks []doctorCheckJSON) string {
	var b strings.Builder
	for _, c := range checks {
		b.WriteString("[" + c.Status + "] " + c.Name + ": " + c.Detail + "\n")
		if c.FixCommand != "" {
			b.WriteString("    fix: " + c.FixCommand + "\n")
		}
	}
	return b.String()
}

func TestDoctorJSON_AllChecksPass(t *testing.T) {
	deps, root, lockPath := doctorFixture(t, false)

	human, humanStderr, err := runDoctor(t, deps)
	if err != nil || humanStderr != "" {
		t.Fatalf("doctor: err %v, stderr %q\n%s", err, humanStderr, human)
	}
	stdout, stderr, err := runDoctor(t, deps, "--json")
	if err != nil || stderr != "" {
		t.Fatalf("doctor --json: err %v, stderr %q\n%s", err, stderr, stdout)
	}
	var doc doctorJSON
	decodeStrict(t, stdout, &doc)

	if doc.Blocking || len(doc.Checks) == 0 {
		t.Fatalf("document = %+v, want checks and no blocker", doc)
	}
	for _, c := range doc.Checks {
		if c.Status == string(prereq.StatusBlocking) || c.Name == "" || c.Detail == "" {
			t.Errorf("check = %+v", c)
		}
	}
	// The same checks, in the same order, with the same text as the human form.
	if got := humanChecks(doc.Checks); got != human {
		t.Errorf("the JSON does not carry what the human form prints:\n%s\nhuman form\n%s", got, human)
	}
	// The human form, byte for byte what doctor printed before --json.
	want := "[OK] config file: deploydeck.yaml is valid\n" +
		"[OK] git version: git 2.43.0\n" +
		"[OK] sf version: sf 2.63.6\n" +
		"[OK] sfdx-git-delta version: sfdx-git-delta 5.35.0\n" +
		"[OK] git repository: repository root: " + root + "\n" +
		"[OK] origin remote: origin remote is configured\n" +
		"[OK] working tree: working tree is clean\n" +
		"[OK] .deploydeck/ gitignore: .deploydeck/ is ignored\n" +
		"[OK] git hooks: no interfering git hooks detected\n" +
		"[OK] commit.gpgsign: commit.gpgsign is not enabled\n" +
		"[OK] gh CLI: gh check skipped (no gh client configured)\n" +
		"[OK] AI model: AI check skipped (no AI client configured)\n" +
		"[OK] Jira: Jira check skipped (jira is not configured)\n" +
		"[OK] instance lock: lock acquired at " + lockPath + "\n"
	if human != want {
		t.Errorf("the human form changed:\n%s\nwant\n%s", human, want)
	}
}

func TestDoctorJSON_Blocked(t *testing.T) {
	deps, root, lockPath := doctorFixture(t, true)

	human, humanStderr, err := runDoctor(t, deps)
	if !errors.Is(err, errDoctorBlocked) || exitCodeFor(err) != 1 {
		t.Fatalf("doctor with a blocker: err %v, want errDoctorBlocked and exit 1", err)
	}
	if humanStderr != "Error: doctor: one or more blocking prerequisites failed\n" {
		t.Errorf("stderr of the human form changed: %q", humanStderr)
	}

	stdout, stderr, err := runDoctor(t, deps, "--json")
	var ee exitError
	if !errors.As(err, &ee) || exitCodeFor(err) != 1 {
		t.Fatalf("doctor --json with a blocker: err %v, want exit status 1 and nothing more to print", err)
	}
	if stderr != "" {
		t.Errorf("with --json nothing goes to stderr, got %q", stderr)
	}
	var doc doctorJSON
	decodeStrict(t, stdout, &doc)

	if !doc.Blocking {
		t.Errorf("blocking = false with a blocking check: %+v", doc)
	}
	blocking, fixes := 0, 0
	for _, c := range doc.Checks {
		if c.Status == string(prereq.StatusBlocking) {
			blocking++
		}
		if c.FixCommand != "" {
			fixes++
		}
	}
	if blocking == 0 || fixes == 0 {
		t.Errorf("the document must carry the blocking checks and their fix commands: %+v", doc.Checks)
	}
	if got := humanChecks(doc.Checks); got != human {
		t.Errorf("the JSON does not carry what the human form prints:\n%s\nhuman form\n%s", got, human)
	}
	// The human form, byte for byte what doctor printed before --json.
	want := "[blocking] config file: config: pollIntervalSeconds must be > 0, got 0\n" +
		"    fix: edit deploydeck.yaml\n" +
		"[blocking] git version: git is not available: git: running git --version: exec: FakeRunner has no canned response for git [--version]\n" +
		"    fix: https://git-scm.com/downloads\n" +
		"[OK] sf version: sf 2.63.6\n" +
		"[blocking] sfdx-git-delta plugin: sfdx-git-delta plugin is not installed\n" +
		"    fix: sf plugins install sfdx-git-delta\n" +
		"[blocking] git repository: " + root + " is not inside a git repository\n" +
		"    fix: git init  # or run deploydeck from inside an existing repository\n" +
		"[OK] gh CLI: gh check skipped (no gh client configured)\n" +
		"[OK] AI model: AI check skipped (no AI client configured)\n" +
		"[OK] Jira: Jira check skipped (jira is not configured)\n" +
		"[OK] instance lock: lock acquired at " + lockPath + "\n"
	if human != want {
		t.Errorf("the human form changed:\n%s\nwant\n%s", human, want)
	}
	// The names an agent parses.
	for _, name := range []string{`"blocking": true`, `"checks"`, `"name"`, `"status"`, `"detail"`, `"fixCommand"`} {
		if !strings.Contains(stdout, name) {
			t.Errorf("the JSON lacks %s:\n%s", name, stdout)
		}
	}
}

func TestDoctorJSON_CheckerErrorIsTheDocument(t *testing.T) {
	deps := Deps{NewChecker: func(string) (*prereq.Checker, error) {
		return nil, errors.New("config: reading deploydeck.yaml: no such file")
	}}

	stdout, stderr, err := runDoctor(t, deps)
	if err == nil || err.Error() != "doctor: config: reading deploydeck.yaml: no such file" || stdout != "" ||
		stderr != "Error: doctor: config: reading deploydeck.yaml: no such file\n" {
		t.Errorf("human form: err %v, stdout %q, stderr %q", err, stdout, stderr)
	}

	stdout, stderr, err = runDoctor(t, deps, "--json")
	var doc jsonError
	decodeStrict(t, stdout, &doc)
	if doc.Error != "doctor: config: reading deploydeck.yaml: no such file" || exitCodeFor(err) != 1 || stderr != "" {
		t.Errorf("--json: error %q, err %v, stderr %q", doc.Error, err, stderr)
	}
}

func TestDoctorCmd_JSONFlag(t *testing.T) {
	c, _, err := newRootCmd(Deps{}).Find([]string{"doctor"})
	if err != nil {
		t.Fatal(err)
	}
	flag := c.Flags().Lookup("json")
	if flag == nil || flag.DefValue != "false" {
		t.Fatalf("doctor should define --json, off by default: %+v", flag)
	}
}
