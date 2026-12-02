# Design: Agent CLI

## Technical Approach

Three layers, each depending only on the one below:

1. **`cmd/deploydeck`**: one file per command. It turns flags into the model's choices, composes the same dependencies as the TUI (`composeAppDeps`, through `defaultAgentDeps`), prints the outcome and maps it to the exit status.
2. **`internal/headless`**: the program loop without a terminal. `Drive` executes commands and feeds messages back until the model waits. `Start`, `Select` and `Prepare` are the fixed openings: past the prerequisites, and to the plan preview.
3. **`internal/app`**: the model, unchanged in what it does. It gains the methods that let a program stand in for the keyboard and read the result, and the hold persistence that makes a run resumable from another process.

`internal/app` still executes nothing itself (`boundary_test.go`): the driver only calls the `tea.Cmd` values the model returns.

## Verified Facts

| Fact | Evidence |
|---|---|
| The pilot confirms every pure-confirmation screen after the plan | `internal/app/autopilot.go` (`checkpoints`, `settle`) |
| Before this change a run was resumable only mid cherry-pick or with a non-terminal job | `internal/app/update.go` (`isResumable`, `resumeInto`) |
| The prerequisite check takes `.deploydeck/lock`; the TUI holds it while open | `internal/prereq/lock.go`; `cmd/deploydeck/agent.go` (`defaultAgentDeps` releases it) |
| `tea.Sequence`'s message type is not exported | `internal/headless/headless.go` (`sequenceOf` recognizes it by reflection) |
| The spinner and the cherry-pick re-poll re-arm themselves for as long as their screen is shown | `internal/app/headless.go` (`Recurring`) |
| A promotion to a pull request needs a real org and `gh`; the conflict, collision, delta and no-`gh` paths were run end to end against a local remote | scratch run of the built binary, see `tasks.md` 7.2 |

## Architecture Decisions

| Decision | Options | Tradeoff | Choice |
|---|---|---|---|
| How agents reach the flow | (a) extract a UI-free engine; (b) run the existing model headless | (a) is a rewrite of code that works and leaves two callers to keep equal. (b) needs the model to say when it waits. | **(b)**. Same result, far less risk, and no second path. |
| Blockers | Wait inside the process, or exit and resume | A waiting process needs a channel to the agent and holds the lock. | Exit with status 2; `resume` takes one decision. |
| Conflicts | Refuse, or let the agent resolve | The agent has the repository and the tools to edit it. | The agent resolves in the repository; `continue` is gated by the TUI's own rule. |
| What a resume stores | Serialize the screen's data, or recompute | Serialized verification, package summary, queue or report can go stale. | Store the hold point and what cannot be recomputed; re-run the steps that decide nothing. |
| Where a resume lands | The last automatic step before the hold, or the hold point itself | Landing one screen early made the action apply to a screen the agent was not told about, and a queue hold impossible to pass. | The screen the hold point names, for automatic and manual runs. |
| The pilot of a resumed run | Engaged, or paused | Engaged, it would push right after a rebuild with no key. | Paused; the screen's key, or the action, continues it. |
| Effects of a resume | Whatever the rebuilt step does, or none | Landing on a result screen posts the validation comment. | No outward effect before a key; the comment is owed and paid on the key. |
| `recreate` | Not exposed, or behind a flag | It is how a stale branch is replaced, and it closes a pull request. | Exposed, with `--confirm-recreate`. |
| Deploy | An action, or nothing | A deploy needs the gate and a typed word in the TUI. | No command and no action. |
| Manual targets | Promote them step by step with `resume`, or refuse | A manual target is one whose owner wants a person on every screen. | `promote --yes` refuses it, and `resume --action` refuses a held run whose target is manual now. `resume` without `--action` still prints it. |
| Push of a run that validated nothing | Any `continue`, or its own flag | A reuse with nothing new lands on the push confirmation without a validation; a plain `continue` would push it unseen. | `continue` there needs `--allow-unvalidated`; the outcome names the flag in `requires`, as it names `--confirm-recreate` on a collision. |
| A job in flight, resumed by a command | Advance like the TUI, or wait | In the TUI the user watches the pilot go on; a command with no action would push with nobody deciding. | `ResumeRun` pauses the pilot: the command waits for the result and stops there. The TUI is unchanged. |
| A reuse with nothing new over an earlier run | The collision record becomes the run, or the earlier run goes on | Two records of one branch could each be delivered. | The earlier run goes on and the collision record is discarded; its earlier job does not count as this reuse's validation. |
| The reason of a hold after a resume | The generic resume text, or the screen's blocker | The agent that looks at a run again must see why it waits. | The screen's blocker; a failed push or pull request creation is kept in the record (`blocker`). |
| Standalone runs | Re-attach their job, or refuse | A standalone run has no flow to continue. | `resume` refuses them. |
| `override` | Override and continue, or override alone | Pressing `enter` on the next screen skipped the queue query and a `queue` stop. | The override key alone; the pilot or a later `continue` moves on. |
| `abort` after the picks | An action, or none | The run has nothing to undo that the agent cannot do with git. | None: a run nobody resumes stays where it is. |
| The working tree at exit | Restore the original branch always, or only when the run ended | A held run needs its branch checked out to be resumed. | Held: left as is. Ended: back to the original branch, under the quit's guard. |
| Stale branch | Trust the record, or compare | A later run can recreate or extend the branch. | Store the head at rest; refuse a resume when it differs. |
| Dirty tree during a conflict | Let it through, or check | A conflict is itself a dirty tree. | Changes only in the files of the commit being picked. |
| Failures of read-only `--json` commands | An outcome, or the error alone | They have no run and no status. | `{"error": …}` on standard output, exit 1. |

## Driver

```
Drive(ctx, model, cmd)
  start(cmd)                               # every command runs on its own goroutine
  loop
    model.Waiting() and nothing awaited -> return model
    not Waiting                         -> start what recurring ticks left held
    nothing running                     -> return ErrStalled
    ctx done                            -> return model, ctx.Err()
    message
      tea.BatchMsg                      -> its commands concurrently
      sequence                          -> its commands in order
      tea.QuitMsg                       -> return model
      otherwise                         -> model, next = model.Update(message)
                                           Waiting and (recurring tick or its descendant) -> hold next
                                           else start(next)
```

`Waiting` is false on the screens that always move on by themselves (commit discovery, branch creation, cherry-picking, validation polling), false on a screen with a result in flight (queue loading, pushing, creating the pull request, a pending title suggestion, a resume being checked), and true everywhere else. The validation poll tick is not recurring: it is what moves a polling run.

## Openings

| Function | Leaves the model on |
|---|---|
| `headless.Start` | the main menu (or the startup resume offer), past the prerequisites. A blocking prerequisite is the error. A dirty tree is let through only while a cherry-pick is in progress and only in the files of the commit being picked (`StrayChanges`). |
| `headless.Select` | the plan preview of a `Selection`, one `ApplySelection` step at a time: decline a startup offer, open the ticket input, discover against the requested target, settle the source, mark the commits, choose the target. |
| `headless.Prepare` | the plan preview from a fresh model (`plan`). A dirty tree is an error here. |

## Commands

```
plan      Prepare -> Outcome
promote   no --yes: plan
          Start -> RunInFlight? PickInProgress? -> Select -> manual target? -> ConfirmPlan -> Run -> LeaveRun
resume    Start -> ResumeRun (standalone? held?) -> action and manual target? -> Run -> ResumeErr?
          -> [ApplyActionWith(action, consent) -> Run] -> LeaveRun
delta     Start -> ApplyDelta steps -> Run -> LeaveRun
validate  Start -> ApplyValidation steps -> Run -> LeaveRun
```

`ApplyActionWith` reads the allowed actions from `Outcome`, so the list an agent is shown and the list that is accepted cannot differ. Its `Consent` carries the two flags an action can need (`--confirm-recreate`, `--allow-unvalidated`); `Outcome.Requires` names them from the same conditions that refuse the action. A key that changes nothing (no command, same state, same push phase, same override flag) is reported as a refusal with the screen's notice.

## Run Record And Hold Persistence

`Model.Update` calls `persistHold` after every message. `holdAt` says whether the run rests and on which screen; the record is rewritten only when the snapshot (hold point, pushed, reused, empty override, delta paths, branch head, blocker) changes, and the in-memory snapshot is updated only after the write succeeded. The branch head is read when the run arrives on a screen, not on every message.

| Field | Written | Used by |
|---|---|---|
| `holdPoint` | at rest; cleared when the run ends | `resumeStepOf`, the history's `En pausa:` line, `runs list` |
| `branchHead` | at rest, and when the validation is launched | `branchMoved`, on every rebuild and on the re-attach to a job in flight |
| `blocker` | at rest on the push and pull request screens | `holdReason` of the rebuilt screen; `not_validated` also selects the rebuild without a report |
| `originalBranch` | when the record is created; inherited from the held run whose promotion branch is checked out | `LeaveRun`, the TUI's quit |
| `sourceBranch`, `commitSubjects` | when the record is created or extended | the rebuilt plan, `runs show` |
| `reused`, `pushed`, `emptyOverride`, `packageXmlPath`, `destructiveChangesPath` | at rest | the rebuilt model |

## Resume

```mermaid
stateDiagram-v2
    [*] --> Checks: ResumeRun / Enter on the history
    Checks --> Refused: branch gone or moved, report unreadable, dirty tree
    Refused --> [*]: record and working tree untouched
    Checks --> Collision: branch_collision
    Checks --> Verification: pick_verification
    Checks --> Delta: delta_generation, package_review, queue_review, validation_start
    Delta --> PackageReview
    PackageReview --> QueueReview: hold point past the package
    Checks --> Result: succeeded, failed, canceled (report read once)
    Result --> PushConfirm: push_preparation, not pushed
    Checks --> PushConfirm: push_preparation, no job
    Checks --> PRData: push_preparation, pushed
```

The mid-cherry-pick resume and the re-attach to a running job are the paths that existed before; they now also restore the reuse flag, the delta paths and the override from the record. The mid-cherry-pick resume restores the commit subjects. The re-attach compares the branch with the head stored when the validation was launched and, when it is a command that resumes (`ResumeRun`), pauses the pilot and owes the validation comment. A rebuild that reads the job's report does not store it again.

## Threat Matrix

| Surface | Change | Control |
|---|---|---|
| `git push -u origin <promotion-branch>` | Reachable with no terminal | `--yes`, an automatic target, and the pilot's rule (this run's validation ended in `Succeeded`); otherwise an explicit `continue` on the push hold, with `--allow-unvalidated` when the run has no successful validation. Never by a `resume` without `--action`, a run re-attached to its job included |
| `gh pr create` | Reachable with no terminal | After the push, with an authenticated `gh`; same command and signed marker |
| Branch delete, local and remote | Reachable through `recreate` | `--confirm-recreate`; only on a collision; only the promotion branch of the plan |
| A held run of a target made manual | Was continuable one screen at a time | `resume --action` is refused before anything is rebuilt |
| `sf project deploy validate` (check only) | Reachable with no terminal | Part of `promote --yes`, of `validate`, and of `continue` on the queue review |
| `sf project deploy quick`, validation cancel, typed deletes | None | No command, no action, no key pressed towards them |
| Working tree | Left on the promotion branch while a run is held | Restored when the run ends; stray changes refused during a conflict; uncommitted changes refuse a checkout |
| Persisted data | New optional record fields | No secret; no schema bump |

## Known Limits

- Hold reasons, step labels, warnings and the notices quoted in refusals are in Spanish. The refusals of a resume are in Spanish except the two that have English wording (branch gone, branch changed).
- `resume` without `--action` decides nothing and reaches nothing outside, but it is not free of local effects: it checks out the promotion branch and re-runs the steps that rebuild the screen (the delta files are written again; the queue or the job's report is read from the org, and the report is not stored again). For a run re-attached to a job in flight it polls until the job ends, storing each report as a poll does.
- A failed queue query holds with `continue` allowed, and `continue` starts the validation without the queue. There is no retry action; resuming the run without an action repeats the query.
- `continue` on a push hold pushes after a failed push or a partial success with no further flag; only a run with no successful validation of its own needs `--allow-unvalidated`. The decision is the caller's.
- On the mid-cherry-pick resume the branch head is not compared: what is on the branch is verified and validated before any push.
- A commit amended between a hold and its resume is refused like any other change of the branch head, and a file renamed while a conflict is being resolved is refused as a change outside the commit being picked.
- After a reuse with nothing new over an earlier run, that run rests unvalidated on the push confirmation even when its own earlier job succeeded for the same commits.
- A failed push or pull request creation is remembered as the hold reason; the error text itself is not stored, so a later `resume` shows the reason without `error`.
- In a standalone delta outcome `ticket` is the internal `standalone-<base>` and `target` is the base branch.
- A promotion whose wait for the validation timed out is reported as `validation_failed` while its job may still be running; `promote` then refuses the same ticket and target as "in flight" and `resume` re-attaches to the job, waits for it and stops on the result.
- `plan` takes the instance lock, so it fails while a TUI is open on the repository.
- After a reuse, `runId` in the outcome can be the id of the earlier run of the branch, not the id the collision was reported with.

## Migration / Rollout

No migration. Existing `run.json` files load unchanged and are resumable only as before.

## Open Questions

None.
