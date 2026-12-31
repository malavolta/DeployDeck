package analyzer

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/malavolta/DeployDeck/internal/exec"
)

func TestService_ScanBuildsArgsAndToleratesViolationExitCode(t *testing.T) {
	ws := t.TempDir()
	var gotReq exec.CommandRequest
	runner := &fakeRunner{
		run: func(ctx context.Context, req exec.CommandRequest) (exec.CommandResult, error) {
			gotReq = req
			// Find --output-file and write JSON report even though exit code is 1.
			for i := 0; i < len(req.Args)-1; i++ {
				if req.Args[i] == "--output-file" {
					payload := `{"violations":[{"rule":"no-console","engine":"eslint","severity":2,"message":"bad","locations":[{"file":"` + filepath.ToSlash(filepath.Join(ws, "a.js")) + `","startLine":4,"startColumn":1}]}]}`
					if err := os.WriteFile(req.Args[i+1], []byte(payload), 0o600); err != nil {
						return exec.CommandResult{}, err
					}
				}
			}
			return exec.CommandResult{ExitCode: 1}, nil
		},
	}

	svc := New(runner)
	maxSev := 3
	violations, err := svc.Scan(context.Background(), ws, "code-analyzer.yml", "Recommended", &maxSev, []string{"a.js", "b.cls"})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if gotReq.Name != "sf" {
		t.Errorf("Name = %q, want sf", gotReq.Name)
	}
	if gotReq.Dir != ws {
		t.Errorf("Dir = %q, want %q", gotReq.Dir, ws)
	}
	// Verify required flags are passed as discrete args (no shell).
	has := func(pair ...string) bool {
		for i := 0; i+len(pair) <= len(gotReq.Args); i++ {
			if reflect.DeepEqual(gotReq.Args[i:i+len(pair)], pair) {
				return true
			}
		}
		return false
	}
	for _, want := range [][]string{
		{"code-analyzer", "run"},
		{"--workspace", ws},
		{"--config-file", "code-analyzer.yml"},
		{"--rule-selector", "Recommended"},
		{"--target", "a.js"},
		{"--target", "b.cls"},
	} {
		if !has(want...) {
			t.Errorf("args %v missing %v", gotReq.Args, want)
		}
	}
	if len(violations) != 1 || violations[0].File != "a.js" || violations[0].Rule != "no-console" {
		t.Fatalf("unexpected violations: %+v", violations)
	}
}

func TestService_ScanFailsWhenNoReportAndNonZeroExit(t *testing.T) {
	runner := &fakeRunner{
		run: func(ctx context.Context, req exec.CommandRequest) (exec.CommandResult, error) {
			return exec.CommandResult{ExitCode: 2, Stderr: []byte("plugin error")}, nil
		},
	}
	svc := New(runner)
	if _, err := svc.Scan(context.Background(), t.TempDir(), "code-analyzer.yml", "", nil, []string{"a.js"}); err == nil {
		t.Fatal("expected error when report is missing and exit code is non-zero")
	}
}

type fakeRunner struct {
	run func(ctx context.Context, req exec.CommandRequest) (exec.CommandResult, error)
}

func (f *fakeRunner) Run(ctx context.Context, req exec.CommandRequest) (exec.CommandResult, error) {
	return f.run(ctx, req)
}
