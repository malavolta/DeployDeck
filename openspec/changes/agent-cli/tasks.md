# Tasks: Agent CLI

Strict TDD: every behavior task is RED (failing test first) then GREEN (minimal code). Test command: `go test ./internal/app/ ./internal/headless/ ./internal/runs/ ./cmd/... -count=1`. Task ids `T1`-`T6`, spec ids `S1`-`S11` and log ids `L5`-`L15` are those of `odd/tasks/agent-cli.md`.

## Phase 1: Headless driver, outcome and plan (T1; spec: "Agent Commands Run The TUI's Model", "Selection As Flags", "Outcome", "Outcome Status", "Exit Status", "Never Interactive") — commit 02f2728

- [x] 1.1 RED: `internal/headless/headless_test.go`: batches and sequences, a quit command, context cancellation, a stalled model, recurring ticks on a waiting model. `internal/app/headless_test.go`: `ApplySelection` per screen and per error, `Waiting` per state, `Outcome` and `ExitCode` per status.
- [x] 1.2 GREEN: create `internal/headless/headless.go` and `internal/app/headless.go`; `cmd/deploydeck/plan.go` and `agent.go` (`defaultAgentDeps`, `emitOutcome`, `renderOutcome`).
- [x] 1.3 `plan` run on a real repository: human form, JSON and the unknown-target error.

## Phase 2: Resume from every hold point (T2; `run-persistence`: "Hold State Recorded On The Run", "Collision Record And Discard"; `run-resume`; `run-history`; `promotion-branch`) — commits 16d8a9e, 431d9e5

- [x] 2.1 RED: `internal/app/resume_hold_test.go`: the hold point per screen, its clearing, the rebuild per hold point, the pilot restored paused, old records unchanged; `internal/runs/writer_test.go`: the new fields round-trip, `Discard`.
- [x] 2.2 GREEN: create `internal/app/resume_hold.go`; `persistHold` in `Model.Update`; the record fields and `Discard` in `internal/runs/writer.go`; `canResume` and the `En pausa:` line in the run history.
- [x] 2.3 Fixes from the independent verification, each with a test that failed first (431d9e5): no validation comment before a key; a bare collision record is never the earlier run; no checkout over uncommitted changes; the older resume paths restore the reuse flag, the delta paths and the override; the history ignores keys while a resume is checked; a reuse with nothing new keeps a record with a phase; a failed hold write is retried; `Discard` refuses any record that is more than a collision.
- [x] 2.4 PRESERVE: existing tests pass unmodified.

## Phase 3: promote and resume (T3; spec: "Promote Consent And Refusals", "Hold And Resume", "Conflict Resolution By The Agent", "Recreate Needs Its Own Flag", "No Deploy And No Typed Confirmation", "One Command At A Time", "Working Tree Of A Headless Run") — commits 5ab1cb8, 5ac4771

- [x] 3.1 RED: `internal/app/headless_actions_test.go`: the allowed actions per screen, each action's key, refusals; `cmd/deploydeck/promote_test.go` and `resume_test.go`: no effect without `--yes`, the three refusals, exit statuses, JSON only on standard output, the lock on every exit path, the branch left at exit.
- [x] 3.2 GREEN: create `internal/app/headless_actions.go`, `cmd/deploydeck/promote.go` and `resume.go`; `headless.Start` and `Select`.
- [x] 3.3 Fixes from the independent verification, each with a test that failed with its fix reverted (5ac4771): `override` presses only its key; a run is rebuilt on the screen its hold point names; `branchHead` and the refusal when the branch changed; a collision is rebuilt without creating anything; stray changes during a conflict are refused; the original branch survives a reuse; flag errors as JSON.

## Phase 4: Standalone modes and read-only commands (T4; spec: "Standalone Delta And Validation Outcomes", "Run Listing And Detail"; `prereq-check`; `release-board`) — commit 0e8a7fa

- [x] 4.1 RED: `internal/app/headless_standalone_test.go`; `cmd/deploydeck/delta_test.go`, `validate_test.go`, `runs_list_test.go`, `doctor_json_test.go`, `release_json_test.go`.
- [x] 4.2 GREEN: create `internal/app/headless_standalone.go`, `cmd/deploydeck/delta.go`, `validate.go`, `runs_list.go`, `doctor_json.go`, `release_json.go`.
- [x] 4.3 PRESERVE: differential check of `doctor`, `release status` and `runs prune` without `--json` against the previous commit: no difference.

## Phase 5: Documentation (T5; no tests; verify by reading and against the binary)

- [x] 5.1 `docs/AGENTES.md`: the loop, one example per hold, the JSON reference, the status and exit-status table, the limits and the practical rules.
- [x] 5.2 `README.md`: an "Agent commands" section with the command table and a pointer to the guide.
- [x] 5.3 `docs/HISTORIAS.md`: HU-025 after HU-024, plus its rows in the implementation order, the estimate table and the e2e index. `docs/ARQUITECTURA.md`: `internal/headless` in the module view and the rule that agent commands run the TUI's model.
- [x] 5.4 OpenSpec change `agent-cli`: proposal, design, tasks, the `agent-cli` spec and the deltas for `run-persistence`, `run-resume`, `run-history`, `promotion-branch`, `prereq-check` and `release-board`.

## Phase 6: Fixes of the second verification (T6; L15 F1-F10; spec: "Never Interactive", "Hold And Resume", "Recreate Needs Its Own Flag", "Outcome"; `run-resume`; `run-persistence`; `promotion-branch`)

- [x] 6a.1 RED, one test per finding, each seen to fail before its fix: `cmd/deploydeck/agent_regress_test.go` (an interrupted validation resumed with and without an action and on a moved branch; no report stored by a resume; recreate from the branch a held run left; the hold reason after a resume; argument errors as JSON; standalone runs refused; a reuse with nothing new over an earlier run; `--allow-unvalidated` and `requires`; a target made manual), `resume_test.go` (the commits of a resumed conflict), `internal/app/resume_hold_test.go`, `headless_test.go` and `headless_actions_test.go` (the same rules on the model, and the TUI's automatic resume of a job in flight unchanged), `internal/runs/writer_test.go` (`blocker`).
- [x] 6a.2 GREEN: `branchHead` written by `validateCmd`, `jobBranchMoved` and the paused pilot of `ResumeRun` (F1); `reportDoneMsg.stored` (F2); `deleteAndRecreateBranchCmd` leaves the branch (F3); `Record.Blocker`, `restBlocker` and `holdReason` (F4); `jsonArgErrors` (F5); the standalone refusal in `ResumeRun` (F6); `onReuseReady` hands a reuse with nothing new to the earlier run (F7); `rehydrateCommits` on the conflict resume (F8); `Consent`, `ApplyActionWith`, `Outcome.Requires` and `--allow-unvalidated` (F9); the manual-target refusal of `resume --action` (F10).
- [x] 6a.3 Tests edited because they pinned a rule L15 changes: `TestResume_Conflict` (F8: the commits of a resumed conflict carry their subjects) and `TestResumeHold_ReuseWithNothingNewKeepsACompleteRecord` (F7: the collision record is the run's only with no earlier run).
- [x] 6a.4 PRESERVE: differential check of the built binary against 3fa3f1a over 39 command lines: the only differences are argument errors printed as JSON under `--json` and the new `--allow-unvalidated` flag.

## Phase 7: Verification

- [x] 7.1 `gofmt -l .` and `go vet ./...` clean; the test command above passed at 5ac4771 (evidence of T3 in `odd/tasks/agent-cli.md`). Phase 5 changes no Go file.
- [x] 7.2 The built binary driven in a scratch repository with a local bare remote and no org access: `plan`; a conflict held, refused while unresolved, resolved and continued; a failed queue query and a validation that could not start; a collision answered with `reuse` and with `abort`; `recreate` without its flag; a push with no `gh` (`delivered_without_pr`); a manual target; a stray change; a second command against the lock; `delta`, `runs list` and `runs show`.
- [ ] 7.3 A full promotion to a pull request against a real sandbox and GitHub repository, driven by an agent.

## Review Workload Forecast

- Delivery: one branch, `feat/agent-cli`, one or two commits per phase.
- Review risk: high for phases 2 and 3. Phase 2 changes resume code the TUI shares; phase 3 lets a program trigger a push and a pull request.
- Review focus: `allowedActions`, `requires`, `ApplyActionWith` and `pressAction` (`internal/app/headless.go`, `headless_actions.go`), which decide what a program can do; `ResumeRun` and the job-in-flight branch of `resumeInto`, which decide what a `resume` without an action may start; `holdAt`, `checkoutHeldBranch` and `rebuildHold` (`internal/app/resume_hold.go`); the refusal order in `promoteOutcome` (`cmd/deploydeck/promote.go`); the release of the lock in `defaultAgentDeps` (`cmd/deploydeck/agent.go`).
