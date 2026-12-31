package analyzer

import "testing"

func TestCompare_RegressionAndNoRegression(t *testing.T) {
	t.Run("no increase passes", func(t *testing.T) {
		target := []Violation{
			{File: "a.js", Engine: "eslint", Rule: "no-magic-numbers", Severity: 3, Line: 1},
			{File: "a.js", Engine: "eslint", Rule: "no-magic-numbers", Severity: 3, Line: 2},
		}
		source := []Violation{
			{File: "a.js", Engine: "eslint", Rule: "no-magic-numbers", Severity: 3, Line: 1},
		}
		res := Compare(target, source, true)
		if !res.Passed {
			t.Fatalf("expected Passed=true, got %+v", res)
		}
		if len(res.Increased) != 0 || len(res.NewViolations) != 0 {
			t.Fatalf("expected empty diff, got %+v", res)
		}
	})

	t.Run("increase fails with summary and detail", func(t *testing.T) {
		target := []Violation{
			{File: "a.js", Engine: "eslint", Rule: "no-magic-numbers", Severity: 3, Line: 1, Message: "old"},
		}
		source := []Violation{
			{File: "a.js", Engine: "eslint", Rule: "no-magic-numbers", Severity: 3, Line: 1, Message: "m1"},
			{File: "a.js", Engine: "eslint", Rule: "no-magic-numbers", Severity: 3, Line: 10, Message: "m2"},
			{File: "a.js", Engine: "eslint", Rule: "no-magic-numbers", Severity: 3, Line: 20, Message: "m3"},
			{File: "new.cls", Engine: "pmd", Rule: "ApexCRUDViolation", Severity: 2, Line: 7, Message: "crud"},
			{File: "unchanged.cls", Engine: "pmd", Rule: "SomeRule", Severity: 4, Line: 2, Message: "same"},
		}
		target = append(target, Violation{File: "unchanged.cls", Engine: "pmd", Rule: "SomeRule", Severity: 4, Line: 2})

		res := Compare(target, source, true)
		if res.Passed {
			t.Fatal("expected Passed=false")
		}
		if len(res.Increased) != 2 {
			t.Fatalf("got %d increased rules, want 2: %+v", len(res.Increased), res.Increased)
		}
		if res.Increased[0] != (RuleDelta{File: "a.js", Engine: "eslint", Rule: "no-magic-numbers", Before: 1, After: 3, Delta: 2}) {
			t.Errorf("increased[0] = %+v", res.Increased[0])
		}
		if res.Increased[1] != (RuleDelta{File: "new.cls", Engine: "pmd", Rule: "ApexCRUDViolation", Before: 0, After: 1, Delta: 1}) {
			t.Errorf("increased[1] = %+v", res.Increased[1])
		}
		if len(res.NewViolations) != 4 {
			t.Fatalf("got %d detailed violations, want 4: %+v", len(res.NewViolations), res.NewViolations)
		}
	})

	t.Run("failOnIncrease false still passes", func(t *testing.T) {
		res := Compare(nil, []Violation{{File: "new.cls", Engine: "pmd", Rule: "R", Severity: 2, Line: 1}}, false)
		if !res.Passed {
			t.Fatal("expected Passed=true when failOnIncrease=false")
		}
		if len(res.Increased) != 1 {
			t.Fatalf("expected increased list preserved even when Passed=true, got %+v", res.Increased)
		}
	})
}
