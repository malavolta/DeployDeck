# Design: Auto Promotion

## Technical Approach

The promotion flow keeps its state machine. Three pieces are added around it:

1. **Advance actions** (`internal/app/advance.go`). The body of each confirmation key is a method on `Model`: `advancePlan`, `advanceVerification`, `confirmPackageReview`, `advanceQueue`, `advanceToPush`, `advancePush`, `advanceCreatePR`. The key handlers call them.
2. **The pilot** (`internal/app/autopilot.go`). `Model.pilot` holds `auto` (the run was launched in automatic mode), `paused`, `hold` (the reason shown) and `blocked` (it paused on a blocker, not on a configured stop). A table of checkpoints declares, for each screen the pilot may confirm, `at(m)`, `hold(m)` and `advance(m)`.
3. **The settle step**. `Model.Update` calls `settle` after every message. Settle applies what a key press means to the pilot, re-engages a pilot whose blocker was cleared, and then, while the pilot is engaged and the model is on a checkpoint, either pauses (hold or configured stop) or runs the advance action.

The progress view (`internal/app/progress.go`) reads the model and writes nothing.

## Verified Facts

| Fact | Evidence |
|---|---|
| The minimal path to a PR takes 12 key actions, 8 of them pure confirmations | Flow analysis, `odd/tasks/auto-promotion.md` L4 |
| `config.Load` defaults `automation.mode` to `auto` and `prTitle` to `formula`; a bare `config.Config{}` resolves to manual | `internal/config/load.go`, `automation.go` (`AutomationFor`) |
| `SucceededPartial` folds into `StateSucceeded` | `internal/app/app.go` (`terminalState`) |
| Reusing a branch with nothing new to apply goes straight to the push confirmation, with no validation in that run | `internal/app/update.go` (`onReuseReady`) |
| The AI suggestion was already requested proactively after the push in manual mode, against the previous spec text | `internal/app/update.go` (`onPrepDone`) |
| A run record written before this change has no `auto` field and loads as a manual run | `internal/runs/writer.go` (`Record.Auto`, `omitempty`) |

## Architecture Decisions

| Decision | Options | Tradeoff | Choice |
|---|---|---|---|
| Where automatic mode lives | (a) `if automatic` in each key handler; (b) one table of checkpoints and one hook after `update` | (a) spreads the rule over the handlers and lets the two flows drift. (b) needs the confirmation bodies extracted first. | **(b)**. The pilot calls the same method the key calls. |
| Consent for push and PR | Per-step keys, or the plan confirmation | Per-step keys are the eight confirmations the feature removes. | The plan preview is always a stop and states the push and the PR. |
| Default | Manual with opt-in, or automatic with opt-out | The user asked for automatic by default. | `auto`; `manual` globally or per target. |
| Production targets | Force manual, or automatic too | Automation ends at the PR; the deploy stays behind the gate and `DESPLEGAR`. | Automatic too; `environments` can override. |
| Key of `environments` | Logical name (`uat`) or target branch / glob | `sandboxes` and `gates` are keyed by branch or glob. | Branch or glob. Exact key first, then globs in sorted order. |
| What the pilot pushes | Any successful validation, or only `Succeeded` | `SucceededPartial` means components or tests did not pass. | Only `Succeeded`, and only a validation of this run. |
| Hold versus configured stop | Whichever is checked first | A real blocker explains the pause better. | The hold reason wins. |
| After a blocker is cleared in place | Wait for the advance key, or continue | The user already acted on the screen (`r` on the queue, `o` on an empty package). | Continue by itself. A configured stop still waits for the key. |
| Pause and re-engage | Per-screen flags, or one rule | A rule in one place covers every back and edit key. | Compare a flow rank before and after each key: forward re-engages, back pauses. |
| Failed push or PR | Retry, or hold | A retry could repeat an outward-facing effect. | Hold; the user retries with the screen's key. |
| AI title in automatic mode | Always ask, never ask, or configurable | A suggestion nobody reads costs a model call. | `prTitle`: `formula` requests nothing; `ai` waits and falls back to the formula title. |
| Progress view | State on the model, or derived | Derived state cannot go stale. | A pure function of the model. |

## Checkpoints

| Checkpoint | State | `stops` name | Holds when | Advance |
|---|---|---|---|---|
| Pick verification | `StatePickVerification` | `verification` | the pick did not finish cleanly; the verification has warnings | `advanceVerification` |
| Package review | `StatePackageReview` | `package` | empty and not overridden; sensitive types; destructive changes | `confirmPackageReview` |
| Queue review | `StateQueueReview`, query finished | `queue` | the query failed | `advanceQueue` |
| Succeeded | `StateSucceeded` with a promotion branch and no inline branch delete | `push` | the report status is not `Succeeded` | `advanceToPush` |
| Push confirm | `StatePushPreparation` / `pushConfirm` | none | a previous push failed; no successful validation in this run | `advancePush` |
| PR ready | `StatePushPreparation` / `pushReady`, `gh` authenticated, no PR URL, no suggestion pending | `pr` | a previous creation failed | accept the suggestion under the `ai` policy when one is ready, then `advanceCreatePR` |

The plan preview is not in the table: it always waits for `enter`.

## Settle

```
Update(msg)
  m, cmd = m.update(msg)
  m, cmd = m.settle(prev, msg, cmd)

settle
  key message   -> afterKey: plan preview -> branch creation arms the pilot;
                   a higher flow rank re-engages, a lower one pauses
  unblocked     -> paused on a blocker and the checkpoint no longer holds -> engaged
  while engaged, at most 8 steps:
    no checkpoint            -> stop
    hold(m) != ""            -> pause with that reason (blocked)
    name listed in stops     -> pause with "parada configurada en automation.stops"
    otherwise                -> advance; if the flow rank did not rise, pause with the notice
```

Flow rank: selection screens 1, plan preview 2, branch creation 3, cherry-picking 4, pick verification 5, delta generation 6, package review 7, queue review 8, validation start 9, polling 10, succeeded 11, push phases 12 to 16. Every other state, the conflict and collision screens included, ranks 0 and never changes the pause state.

Arming: `auto = standaloneMode == "" && sourceRunID == "" && AutomationFor(target).Auto`.

## PR Title

`onPrepDone` requests no suggestion when the pilot is engaged and the policy is `formula`. With `ai` it requests it as in manual mode; the PR checkpoint does not apply while `aiPending`. When the suggestion arrives the checkpoint sets `aiAccepted` and creates the PR. A failed request leaves no suggestion, so `effectiveTitle()` returns the formula title.

## Resume

`runs.Record.Auto` is written when the run is created (`onBranchCreated`) and when a reused branch gains commits (`onReuseReady`). `resumeInto` sets `pilot.auto = rec.Auto && AutomationFor(rec.Target).Auto`, in both resume branches, so a target that is manual now resumes manually.

## Progress View

`progressSteps(m)` returns nine steps in order: rama de promoción, cherry-picks, verificación, delta, package, cola de deploys, validación, push, PR. Steps before the current one are done and steps after it are pending. It returns nothing outside the flow.

| Screen | Current step | Status |
|---|---|---|
| Branch creation / branch collision | rama de promoción | running / held |
| Cherry-picking / conflict / aborted | cherry-picks | running / held / failed |
| Pick verification | verificación | held while the pilot is paused, else running |
| Delta generation | delta | failed with an sgd error, else running |
| Package review | package | held while paused, else running |
| Queue review | cola de deploys | failed with a query error, held while paused, else running |
| Validation start | validación | failed with a CLI error, else running |
| Polling / cancel confirmation | validación | running |
| Failed / canceled | validación | failed |
| Succeeded | push | held while paused, else pending |
| Push confirm | push | failed after a failed push, held while paused, else running |
| Pushing | push | running |
| PR data | PR | done with a URL (every step done), failed after a failed creation, pending without an authenticated `gh`, held while paused, else running |

An error on the screen wins over a pause, so a failed queue query, push or PR shows as failed, not held. On the push screens of a run with no successful validation (a reused branch with nothing new), verificación through validación stay pending: that run did none of them.

`progressTimeline()` renders the list as `  [OK] rama de promoción · [..] cherry-picks · [--] verificación …`, breaking between steps so no line is wider than the window, and is empty unless the run on screen is an automatic normal promotion (`pilot.auto` and not a re-promotion or standalone mode). `View()` is `updateBanner + pauseBanner + progressTimeline + viewBody`. When the pause line or the timeline is present, the body is rendered with the window height reduced by those lines, so windowed lists still fit.

## File Changes

| File | Action | Description |
|---|---|---|
| `internal/config/automation.go` | Create | `AutomationConfig`, `AutomationEnvConfig`, `Automation`, `AutomationFor`, `StopsAt`, `validateAutomation` |
| `internal/config/config.go`, `load.go`, `validate.go` | Modify | `Automation` field; defaults; call `validateAutomation` |
| `internal/app/advance.go` | Create | The advance actions |
| `internal/app/keys.go` | Modify | Key handlers call the advance actions |
| `internal/app/autopilot.go` | Create | `pilot`, `checkpoints`, `flowRank`, `afterKey`, `unblocked`, `settle`, `pauseBanner`, `planConsent` |
| `internal/app/app.go`, `update.go` | Modify | `Model.pilot`; settle hook in `Update`; title policy in `onPrepDone`; `Auto` saved and restored |
| `internal/app/progress.go` | Create | `progressSteps`, `progressTimeline`, `deliveredWithoutPR` |
| `internal/app/view.go` | Modify | `View()` composes the pause line and the timeline; plan consent line; delivered-without-PR line |
| `internal/runs/writer.go` | Modify | `Record.Auto` |
| `README.md`, `docs/HISTORIAS.md` | Modify | `automation` section; HU-024 |

## Testing Strategy (Strict TDD)

| Layer | What | Approach |
|---|---|---|
| Unit | `automation` config | Defaults in `Load`, `AutomationFor` resolution order, the five validation texts |
| Unit | Advance actions | No new tests: every existing key test passes unmodified |
| Unit | Pilot | Through `Model.Update`: each checkpoint advances in auto and waits in manual; each hold; configured stops; pause and re-engage; cleared blocker; title policy; record field; resume |
| Unit | Progress | Table over the phases for `progressSteps`; `View()` with and without the timeline; wrapping; delivered without PR |
| Regression | Manual mode | `testConfig()` is a bare literal and resolves to manual: golden, footer-parity and view tests are untouched |

## Threat Matrix

| Surface | Change | Control |
|---|---|---|
| `git push -u origin <deploy-branch>` | Runs without its own key in automatic mode | Only after the plan was confirmed and this run's validation ended in `Succeeded`; same command, same runner |
| `gh pr create` | Runs without its own keys in automatic mode | Only with an authenticated `gh`, no existing PR and no failed attempt; body and signed marker are built by the unchanged `createPRCmd` |
| Local model request | Sent without a key under `prTitle: ai` | Only when `ai` is enabled (validated); the same request the manual flow sends |
| Real deploy | None | Quick deploy is not a checkpoint |
| Persisted data | `auto` boolean in `run.json` | No secret, optional, no schema bump |

## Known Limits

- The delivered-without-PR line always says `gh no está autenticado`, also when `gh` is absent or its check timed out; the line under it names the actual cause.
- The conflict and collision screens show no pause line: the pilot is not waiting on a checkpoint there, the screen itself is the stop. The timeline marks the step as held.
- After a failed step on a screen outside the checkpoint table (delta generation, validation start), the pilot stays armed and continues once the user's retry succeeds.

## Migration / Rollout

No migration. An existing `deploydeck.yaml` without `automation` loads as `mode: auto`, `prTitle: formula`. Existing `run.json` files load as manual runs.

## Open Questions

None.
