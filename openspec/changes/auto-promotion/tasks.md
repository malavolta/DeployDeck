# Tasks: Auto Promotion

Strict TDD: every behavior task is RED (failing test first) then GREEN (minimal code). Test command: `go test ./internal/app/ ./internal/config/ ./internal/runs/ ./cmd/... -count=1`. Task ids `T1`-`T4` and spec ids `S1`-`S12` are those of `odd/tasks/auto-promotion.md`.

## Phase 1: Configuration (T1; spec: "Automation Configuration") — commit 0144d91

- [x] 1.1 RED: `internal/config/automation_test.go`: `Load` defaults (`mode: auto`, `prTitle: formula`), a bare `Config{}` resolving to manual, `AutomationFor` (exact key, glob, top-level mode, an entry with an empty mode), `StopsAt`, and the five validation texts.
- [x] 1.2 GREEN: create `internal/config/automation.go`; add the `Automation` field in `config.go`; default it in `load.go`; call `validateAutomation` from `validate.go`.

## Phase 2: Advance actions (T2; spec: "The Pilot Runs The Screen's Own Confirmation") — commit d2dab37

- [x] 2.1 Create `internal/app/advance.go` with `advancePlan`, `advanceVerification`, `advanceQueue`, `advanceToPush`, `advancePush` and `advanceCreatePR`; the key handlers in `keys.go` call them (`confirmPackageReview` already existed).
- [x] 2.2 PRESERVE: `go test ./internal/app/ ./cmd/...` passes with no test modified.

## Phase 3: Pilot (T3; spec: "Automatic Run Starts At The Plan Confirmation", "Checkpoints And Holds", "Configured Stops", "Pause And Re-Engage", "PR Title Policy", "Resume Honors The Launch Mode") — commits c14dad4, 97b283f

- [x] 3.1 RED: `internal/app/autopilot_test.go` through `Model.Update`: each checkpoint advances in auto and waits in manual; every hold with its pause line; a configured stop; the push from the success screen with no key; a failed push and a failed PR hold without a retry; an unauthenticated `gh` creates no PR; back and edit keys pause; both title policies; the record field; resume; no arming for re-promotion or the standalone modes; the plan preview's consent line.
- [x] 3.2 GREEN: create `internal/app/autopilot.go`; add `Model.pilot`; call `settle` from `Model.Update`; apply the title policy in `onPrepDone`; save `Auto` in `onBranchCreated` and `onReuseReady`; restore it in `resumeInto`; add `Record.Auto` in `internal/runs/writer.go`; compose the pause line in `View()` and the consent line in the plan preview.
- [x] 3.3 Fixes from the independent verification, each with a test that failed first (97b283f): a report left by an earlier run in the same session no longer counts as this run's validation; the pause line shows only on a checkpoint; a blocker cleared in place lets the pilot continue.

## Phase 4: Progress view (T4; spec: "Progress Steps", "Delivered Without A PR"; `tui-presentation`: "Automatic Run Progress Timeline")

- [x] 4.1 RED: `internal/app/progress_test.go`: `progressSteps` per phase (table), no steps outside the flow, a push with no validation in the run, the timeline in `View()` for an automatic run and its absence for a manual one, its place under the pause line, wrapping to the window width, the PR step done next to the URL, and the delivered-without-PR line.
- [x] 4.2 GREEN: create `internal/app/progress.go` (`progressSteps`, `progressTimeline`, `deliveredWithoutPR`); `View()` adds the timeline under the pause line; `viewPRData` adds the delivered-without-PR line.
- [x] 4.3 PRESERVE: golden, footer-parity and view tests pass unmodified.

## Phase 5: Documentation (no tests; verify by reading)

- [x] 5.1 `README.md`: the `automation` block in the configuration sample and an "Automatic promotion" section.
- [x] 5.2 `docs/HISTORIAS.md`: add HU-024 after HU-023, plus its rows in the implementation order, the estimate table and the e2e index.
- [x] 5.3 OpenSpec change `auto-promotion`: proposal, design, tasks, the `auto-promotion` spec and the deltas for `push-pr-preparation`, `deploy-queue`, `ai-pr-summary` and `tui-presentation`.

## Phase 6: Verification

- [x] 6.1 `gofmt -l internal/`, `go vet ./...`, `go test ./internal/app/ ./internal/config/ ./cmd/... -count=1`.
- [ ] 6.2 Manual check of an automatic run against a real repository and sandbox.

## Review Workload Forecast

- Delivery: one branch, `feat/auto-promotion`, one commit per phase.
- Review risk: high for phase 3. Push and PR creation are outward-facing and now run without a key on their own screens.
- Review focus: the checkpoint table and `settle` (`internal/app/autopilot.go`); `validatedClean` and `validated`, which decide what may be pushed; the title policy branch of `onPrepDone` (`internal/app/update.go`).
