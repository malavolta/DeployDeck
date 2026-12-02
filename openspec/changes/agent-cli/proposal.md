# Proposal: Agent CLI

## Intent

DeployDeck is a terminal UI: every choice is a key. An AI agent cannot press keys, so it cannot promote a ticket with it. The user asked for a CLI for AI agents that uses the same code, only adapted to agents ("cli para agentes de ia que usen el mismo codigo solo adaptado a agentes").

This change adds commands that run the TUI's own model without a terminal. The choices the first screens ask for become flags, the run stops where the TUI would wait for a person, and each command ends with a structured result and an exit status. A stopped run is resumed, from another process, with one decision at a time.

**Delivery phase:** Fase 5 Productizacion. Implements HU-025.

## Scope

### In Scope
- `deploydeck plan`, `promote`, `resume`, `delta`, `validate`, `runs list` and `runs show`, each with `--json`.
- `--json` on `deploydeck doctor` and `deploydeck release status`.
- A headless driver (`internal/headless`) that runs the `internal/app` model: it executes the commands the model returns and stops when the model waits for a key.
- A structured outcome built from the model (status, steps, hold reason, allowed actions, conflicted files, run id, URLs) and an exit status per outcome.
- Resume from every screen where the flow stops: the run record stores the hold point and what cannot be recomputed. The TUI's run history resumes those runs too.
- Safety rules for unattended use: `--yes` as the plan confirmation, no promotion of a manual target, `--confirm-recreate`, `--allow-unvalidated` for the push of a run that validated nothing, no action on a target that became manual, no deploy, no typed confirmation, one command at a time per repository, a refused resume when the branch changed, and no unrelated change carried through a conflict.
- Docs: README, `docs/AGENTES.md`, HU-025 in `docs/HISTORIAS.md`, `docs/ARQUITECTURA.md`.

### Out of Scope
- Quick deploy. It has no command and no action.
- Cancelling a validation, deleting a run's branch, branch cleanup and re-promotion to the next environment. They stay in the TUI.
- A retry action. A failed delta or a validation that could not start accepts no action; resuming the run rebuilds it up to the queue review.
- A lock that waits. A second command fails; it does not queue.
- Translating the TUI's Spanish texts. Hold reasons, step labels and the notices quoted in refusals are the TUI's own.

## Capabilities

### New Capabilities
- `agent-cli`: the commands, the headless driver's contract, the outcome and its JSON fields, the exit statuses, the never-interactive rule, hold and resume with the actions per screen, conflict resolution by the agent, the safety rules, the lock and the working-tree rule.

### Modified Capabilities
- `run-persistence`: the record's hold state (`holdPoint`, `branchHead`, `originalBranch` and the rest), the collision record and `Discard`, and which record a reuse continues.
- `run-resume`: resume from every hold point, with no outward effect before a key, and its refusals.
- `run-history`: `Enter` resumes a held run; the `En pausa:` line.
- `promotion-branch`: a branch collision is recorded and can be answered from another process.
- `prereq-check`: `doctor --json`.
- `release-board` (pending change): `release status --json`.

## Approach

The model is not split into a UI and an engine. It is run as it is: `Model.Waiting` says when it needs a key, `Model.ApplySelection`, `ConfirmPlan` and `ApplyAction` press the key the screen offers, and `Model.Outcome` describes the screen it stopped on. `internal/headless` is the Bubble Tea program loop with the terminal taken out. A headless run therefore cannot take a path the TUI does not have, and every later change to the flow reaches the agent commands with no second implementation to update.

On an automatic target, `promote --yes` confirms the plan and the pilot of `auto-promotion` confirms the rest. Where the pilot holds, or on a screen that is a stop by itself (conflict, collision, a failed step), the command exits with the held outcome.

A held run is resumed by running again the last steps that decide nothing (verification, delta, queue query, report read, pull request preparation), so only what cannot be recomputed is stored in the record.

## Affected Areas

| Area | Impact | Description |
|------|--------|-------------|
| `internal/headless/headless.go` | New | `Drive`, `Run`, `Start`, `Select`, `Prepare` |
| `internal/app/headless.go` | New | `Selection`, `ApplySelection`, `PassPrereqs`, `StrayChanges`, `Waiting`, `Recurring`, `Outcome`, statuses, actions, screen names |
| `internal/app/headless_actions.go` | New | `ConfirmPlan`, `ApplyAction`, `RunInFlight`, `LeaveRun` |
| `internal/app/headless_standalone.go` | New | `ApplyDelta`, `ApplyValidation`, `SummarizeReport`, the standalone outcome |
| `internal/app/resume_hold.go` | New | hold persistence, collision record, rebuild per hold point, `ResumeRun`, `ResumeErr` |
| `internal/app/update.go`, `keys.go`, `view.go`, `keymap.go`, `app.go` | Modified | hold persistence after every message, resume routing, the history's `En pausa:` line and guard |
| `internal/runs/writer.go` | Modified | the record's new fields, `Discard` |
| `internal/git/service_readonly.go` | New | `BranchHead`: the commit a branch points at, read from the refs |
| `cmd/deploydeck/agent.go`, `plan.go`, `promote.go`, `resume.go`, `delta.go`, `validate.go`, `runs_list.go` | New | the commands |
| `cmd/deploydeck/doctor_json.go`, `release_json.go`, `main.go`, `release.go` | New / Modified | `--json` on `doctor` and `release status`; flag errors as JSON |
| `README.md`, `docs/AGENTES.md`, `docs/HISTORIAS.md`, `docs/ARQUITECTURA.md` | Modified / New | Documentation |

## Risks

| Risk | Likelihood | Mitigation |
|------|------------|------------|
| An agent pushes a branch and opens a pull request with nobody watching | High (by design) | Only with `--yes`, only on a target whose automation mode is automatic, and only what the pilot would push: a validation of this run that ended in `Succeeded`. Everything else is a hold the agent has to answer. |
| An agent answers a hold a person should have looked at (a partial promotion, a `SucceededPartial`, a branch nobody validated) | Med | The hold reason and the allowed actions are in the outcome; `docs/AGENTES.md` says which holds need a person. The code does not stop a `continue`, except on the push of a run that validated nothing, which needs `--allow-unvalidated`. |
| An agent deletes a branch and closes its pull request | Low | `recreate` needs `--confirm-recreate`. |
| A resume pushes content the run never validated | Low | The record stores the branch head when the run rests and when its validation is launched; a resume is refused when it differs. Not compared on the mid-cherry-pick path. A `resume` without `--action` never pushes. |
| An agent's unrelated edits travel into the promotion | Low | During a conflict, changes are accepted only in the files of the commit being picked; otherwise the working-tree prerequisite blocks. |
| Resume changes the TUI | Med | Records without the new fields behave as before; the startup offer keeps its rule; existing tests pass unmodified. |
| Two commands race on one working tree | Low | The instance lock; the second command fails. |

## Rollback Plan

The commands are additive: not calling them leaves the TUI as it was, except that its run history now resumes held runs. To remove the feature, revert the branch. The run record's new fields are optional and older builds ignore them; a record that only records a branch collision shows in an older build's history as a run with no phase and can be deleted by hand under `.deploydeck/runs/`. A held run leaves its promotion branch checked out: check out another branch before reverting.

## Dependencies

- None new. `gh` remains optional: without it a run ends as `delivered_without_pr`.
- `promote` needs `automation.mode` to resolve to `auto` for the target (the `auto-promotion` change).

## Success Criteria

- [x] `plan` prints the plan of a real repository and changes nothing.
- [x] `promote --yes` stops on a real conflict with exit status 2; the conflict is resolved in the repository and `resume --action continue` carries the run on.
- [x] A branch collision is answered from another process with `reuse` or `abort`; `recreate` is refused without `--confirm-recreate`.
- [x] No effect without `--yes`; a manual target is refused; no state or action reaches the deploy or a typed confirmation.
- [x] Records written before this change load and resume as before; existing tests pass unmodified.
- [ ] A full promotion to a pull request against a real sandbox and GitHub repository, driven by an agent.
