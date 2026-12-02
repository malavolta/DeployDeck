# Delta for Prerequisite Check

`deploydeck doctor` gains `--json` (HU-025). The checks, their order and the exit status are unchanged.

## ADDED Requirements

None.

## MODIFIED Requirements

### Requirement: `deploydeck doctor` CLI Subcommand

The system SHALL expose the same prerequisite checks as a `deploydeck doctor` CLI subcommand, which SHALL exit with a non-zero exit code, distinct from the success case, when any blocking check fails. With `--json` the command SHALL print one JSON document on standard output and nothing else: `blocking` (true when at least one check is blocking) and `checks`, in the order of the human form, each with `name`, `status` (`OK`, `warning` or `blocking`), `detail` and, when the check has one, `fixCommand`. The exit status with `--json` SHALL be that of the human form: 1 when `blocking` is true, with nothing written to standard error. A failure to run the checks SHALL be `{"error": "<message>"}` on standard output with exit status 1.
(Previously: the command had no `--json` flag.)

#### Scenario: Doctor exits non-zero on blockers
- GIVEN at least one blocking `PrereqCheck`
- WHEN `deploydeck doctor` runs
- THEN the process exits with a non-zero exit code distinct from success

#### Scenario: JSON document with a blocker
- GIVEN a sandbox alias the Salesforce CLI does not know
- WHEN `deploydeck doctor --json` runs
- THEN standard output is one JSON document with `blocking: true` and a check with `status: "blocking"` and a `fixCommand`
- AND the exit status is 1 and standard error is empty

#### Scenario: JSON document without blockers
- GIVEN every check is OK or a warning
- WHEN `deploydeck doctor --json` runs
- THEN `blocking` is false and the exit status is 0

## REMOVED Requirements

None.
