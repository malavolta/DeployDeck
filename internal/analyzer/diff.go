package analyzer

import "sort"

// Compare groups target and source violations by (file, engine, rule) and
// returns every rule whose count increased in source relative to target (new
// files implicitly have count 0 in target). Passed is true when no rule
// increased or when failOnIncrease is false.
func Compare(targetViolations, sourceViolations []Violation, failOnIncrease bool) DiffResult {
	before := make(map[RuleKey]int, len(targetViolations))
	for _, v := range targetViolations {
		before[RuleKey{File: v.File, Engine: v.Engine, Rule: v.Rule}]++
	}

	after := make(map[RuleKey]int, len(sourceViolations))
	for _, v := range sourceViolations {
		after[RuleKey{File: v.File, Engine: v.Engine, Rule: v.Rule}]++
	}

	increasedSet := make(map[RuleKey]bool)
	var increased []RuleDelta
	for key, afterCount := range after {
		beforeCount := before[key]
		if afterCount > beforeCount {
			increasedSet[key] = true
			increased = append(increased, RuleDelta{
				File:   key.File,
				Engine: key.Engine,
				Rule:   key.Rule,
				Before: beforeCount,
				After:  afterCount,
				Delta:  afterCount - beforeCount,
			})
		}
	}

	sort.Slice(increased, func(i, j int) bool {
		if increased[i].File != increased[j].File {
			return increased[i].File < increased[j].File
		}
		if increased[i].Engine != increased[j].Engine {
			return increased[i].Engine < increased[j].Engine
		}
		return increased[i].Rule < increased[j].Rule
	})

	var newViolations []Violation
	for _, v := range sourceViolations {
		if increasedSet[RuleKey{File: v.File, Engine: v.Engine, Rule: v.Rule}] {
			newViolations = append(newViolations, v)
		}
	}

	sort.Slice(newViolations, func(i, j int) bool {
		if newViolations[i].File != newViolations[j].File {
			return newViolations[i].File < newViolations[j].File
		}
		if newViolations[i].Line != newViolations[j].Line {
			return newViolations[i].Line < newViolations[j].Line
		}
		if newViolations[i].Severity != newViolations[j].Severity {
			return newViolations[i].Severity < newViolations[j].Severity
		}
		if newViolations[i].Engine != newViolations[j].Engine {
			return newViolations[i].Engine < newViolations[j].Engine
		}
		return newViolations[i].Rule < newViolations[j].Rule
	})

	return DiffResult{
		Passed:        len(increased) == 0 || !failOnIncrease,
		Increased:     increased,
		NewViolations: newViolations,
	}
}
