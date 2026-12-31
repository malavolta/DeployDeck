package analyzer

import (
	"path/filepath"
	"testing"
)

func TestParseReport_NormalizesPathsAndFiltersSeverity(t *testing.T) {
	ws := filepath.Join(t.TempDir(), "proj")
	absFile := filepath.Join(ws, "force-app", "main", "default", "lwc", "comp", "comp.js")
	raw := []byte(`{
  "violations": [
    {
      "rule": "no-magic-numbers",
      "engine": "eslint",
      "severity": 3,
      "message": "  No magic number: 42.  ",
      "primaryLocationIndex": 0,
      "locations": [{"file": "` + filepath.ToSlash(absFile) + `", "startLine": 12, "startColumn": 5}]
    },
    {
      "rule": "info-rule",
      "engine": "pmd",
      "severity": 5,
      "message": "Info only",
      "locations": [{"file": "force-app/main/default/classes/A.cls", "startLine": 3, "startColumn": 1}]
    }
  ]
}`)

	maxSev := 3
	got, err := ParseReport(raw, ws, &maxSev)
	if err != nil {
		t.Fatalf("ParseReport: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d violations, want 1: %+v", len(got), got)
	}
	v := got[0]
	wantFile := "force-app/main/default/lwc/comp/comp.js"
	if v.File != wantFile {
		t.Errorf("File = %q, want %q", v.File, wantFile)
	}
	if v.Engine != "eslint" || v.Rule != "no-magic-numbers" || v.Severity != 3 || v.Line != 12 || v.Column != 5 {
		t.Errorf("unexpected violation fields: %+v", v)
	}
	if v.Message != "No magic number: 42." {
		t.Errorf("Message = %q, want trimmed message", v.Message)
	}
}

func TestParseReport_InvalidJSON(t *testing.T) {
	if _, err := ParseReport([]byte("not json"), "/ws", nil); err == nil {
		t.Fatal("expected error for invalid JSON")
	}
}
