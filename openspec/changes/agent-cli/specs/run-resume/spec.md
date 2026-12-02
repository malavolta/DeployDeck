# Delta for Run Resume

A run can now be resumed from every screen where the flow stops, by the TUI's run history and by `deploydeck resume` (`agent-cli`, HU-025). The startup offer is unchanged: it is still made only for a cherry-pick in progress or a validation that has not finished.

## ADDED Requirements

### Requirement: Resume From Every Hold Point

A promotion run whose record has a `holdPoint` SHALL be resumable from the run history and from `deploydeck resume`. The run SHALL be rebuilt on the screen its hold point names by running again the steps that lead to it and decide nothing, so what those steps compute is not stored:

| `holdPoint` | Rebuilt by |
|---|---|
| `branch_collision` | restoring the plan and showing the collision; nothing is created |
| `cherry_pick_conflict` | the existing mid-cherry-pick resume, only while the repository is still in that cherry-pick; the commits get their subjects back from the record |
| `pick_verification` | the post-pick verification |
| `delta_generation`, `package_review` | the delta generation, which lands on the package review; an accepted empty package gets its override back |
| `queue_review`, `validation_start` | the delta generation, the package confirmation and the queue query; it stops on the queue review |
| `succeeded`, `failed`, `canceled` | one read of the persisted job's report, which lands on its result screen |
| `push_preparation`, not pushed, with a job | the report and then the push confirmation |
| `push_preparation`, not pushed, without a job or with `blocker: "not_validated"` (a reuse with nothing new) | the push confirmation, with no validation of its own |
| `push_preparation`, pushed | the pull request preparation, which lands on the pull request data |

Before anything changes, the resume SHALL check the run and prepare the repository: the report is read first when the screen needs it, then the promotion branch is compared and checked out. The pilot SHALL be restored as the record and the current configuration decide (`auto` in the record, a target that still resolves to automatic, and not a re-promotion) and SHALL start paused with `run reanudado: confirma para continuar`: the rebuilt screen's own key continues the run. A record without a `holdPoint` SHALL be resumable only by the rules that predate it.

A rebuild that reads the job's report SHALL NOT persist it again: the run directory keeps the files it had, and the outcome's `reportPath` names the newest stored report.

The re-attach to a validation job that has not finished keeps its place before the hold points. From the run history an automatic run SHALL keep advancing by itself once the job succeeds, as before this change. Through `Model.ResumeRun` (what `deploydeck resume` calls) the pilot SHALL be paused with `run reanudado: confirma para continuar` and the validation comment of the result SHALL be owed, so the run stops on the result screen. `Model.ResumeRun` SHALL refuse a standalone run.

#### Scenario: A run held on the package review
- GIVEN a record with `holdPoint: "package_review"`
- WHEN it is resumed
- THEN the promotion branch is checked out, the delta is generated again and the package review is shown

#### Scenario: A run held on the queue is rebuilt on the queue
- GIVEN a record with `holdPoint: "queue_review"`, automatic or not
- WHEN it is resumed
- THEN the model rests on the queue review with the queue queried, and no validation has started

#### Scenario: The pilot comes back paused
- GIVEN a record with `auto: true` whose target still resolves to automatic
- WHEN it is resumed
- THEN no checkpoint is confirmed until the rebuilt screen's key is pressed, and after it the pilot confirms the following ones

#### Scenario: Looking at a result stores no report
- GIVEN a run held on `succeeded`, on the push confirmation or on the pull request
- WHEN it is resumed and no key is pressed
- THEN the run directory has the same files as before

#### Scenario: A job in flight, resumed by a command
- GIVEN an automatic run whose validation job has not finished
- WHEN it is resumed with `Model.ResumeRun` and the job ends in `Succeeded`
- THEN the model rests on the result screen and nothing was pushed
- AND WHEN it is resumed with `Enter` on the run history instead
- THEN the pilot pushes and opens the pull request by itself

#### Scenario: A collision is rebuilt without creating anything
- GIVEN a record with `holdPoint: "branch_collision"`
- WHEN it is resumed
- THEN the collision screen is shown and no branch was created or picked onto

### Requirement: A Resume Has No Outward Effect

Until a key is pressed on the rebuilt screen, a resume SHALL NOT push, create or comment on a pull request, start or cancel a validation, or deploy. The validation comment that landing on a result screen would post SHALL be held back and posted when the user, or an agent's action, continues the run from that screen or from the push confirmation. A queue query that answers "no permission" during a resume SHALL leave the run on the queue review with `sin permiso de Tooling API para ver la cola de deploys; Enter inicia la validación` instead of starting the validation.

#### Scenario: The validation comment waits for the key
- GIVEN a run held on `succeeded` whose pull request exists
- WHEN it is resumed
- THEN no comment is posted
- AND WHEN `p` is pressed
- THEN the comment is posted once

### Requirement: Resume Refusals Leave The Record Untouched

A resume SHALL be refused, with the record and the working tree as they were, when:

| Condition | Reason |
|---|---|
| The promotion branch no longer exists (for a collision: neither locally nor on origin) | `la rama <b> ya no existe`; to a program: `run <id> cannot be resumed: branch <b> no longer exists` |
| The promotion branch does not point at the record's `branchHead` (also on the re-attach to a job in flight, whose record stores the head when the validation is launched) | `la rama <b> cambió después de que este run se detuvo; inicia una nueva promoción`; to a program: `run <id> no longer matches branch <b>: the branch changed after this run stopped; start a new promotion` |
| The promotion branch must be checked out and tracked files have uncommitted changes | `hay cambios sin confirmar en <n> archivo(s) (<files>); confírmalos o guárdalos con git stash antes de reanudar` |
| The result screen needs the job's report and it cannot be read | `no se pudo leer el reporte del job <job>: <cause>` |
| A cherry-pick is in progress in the repository | `hay un cherry-pick en curso en el repositorio` |

The run history SHALL show the refusal as `no se puede reanudar el run <id>: <reason>`. A record without a `branchHead` SHALL NOT be compared. The branch head is not compared on the mid-cherry-pick resume of a `cherry_pick_conflict` hold.

#### Scenario: The branch moved
- GIVEN a held run whose branch was recreated by a later run
- WHEN it is resumed
- THEN the resume is refused with the branch-changed reason and nothing is pushed

#### Scenario: Uncommitted changes
- GIVEN a held run, a different branch checked out and a modified tracked file
- WHEN it is resumed
- THEN the resume is refused and `HEAD` did not move

## MODIFIED Requirements

None.

## REMOVED Requirements

None.
