# Delta for Agent CLI

Implements HU-025 (`docs/HISTORIAS.md`). "Agent command" means one of `plan`, `promote`, `resume`, `delta`, `validate`, `runs list`, `runs show`. "The model" is the `internal/app` `Model` the TUI runs. "The pilot" is the automatic pilot of the `auto-promotion` capability. Texts in Spanish are the TUI's own and are quoted as the commands print them.

## ADDED Requirements

### Requirement: Agent Commands

The binary SHALL expose these commands. Each SHALL accept `--json`; without it the command SHALL print a human-readable form of the same result.

| Command | Does | Effects |
|---|---|---|
| `deploydeck plan --ticket TICKET --target BRANCH [--source S] [--commits a,b]` | builds the promotion plan | none |
| `deploydeck promote --ticket TICKET --target BRANCH [--source S] [--commits a,b] --yes` | runs the promotion up to the pull request | promotion branch, cherry-picks, delta files, check-only validation, push, pull request |
| `deploydeck resume --run ID [--action ACTION] [--confirm-recreate] [--allow-unvalidated]` | brings a held run back and takes one decision | those of the action |
| `deploydeck delta --base BRANCH` | generates the standalone delta of `HEAD` against `origin/BRANCH` | manifests and a run record |
| `deploydeck validate --manifest PATH --target BRANCH` | validates a manifest against the sandbox of `BRANCH` (check only) | a validation job and a run record |
| `deploydeck runs list` | lists the local runs, newest first | none |
| `deploydeck runs show ID` | one run: record, commits, latest report | none |

`--commits` SHALL take full SHAs or unique prefixes, comma-separated. `--source` SHALL accept the branch with or without `origin/`. `--base` SHALL accept the branch with or without `origin/`. A relative `--manifest` SHALL be resolved from the working directory. `validate` SHALL accept only a target that has a sandbox configured.

#### Scenario: plan changes nothing
- GIVEN a repository with a ticket branch and a configured target
- WHEN `deploydeck plan --ticket PROJ-1 --target UAT --json` runs
- THEN the outcome has `status: "planned"` and `screen: "plan_preview"`, with the commits, the promotion branch name and the org
- AND no branch, no run record and no push exist afterwards

#### Scenario: promote without --yes is plan
- GIVEN the same repository
- WHEN `deploydeck promote --ticket PROJ-1 --target UAT` runs without `--yes`
- THEN the outcome is the one `plan` prints and nothing is changed

#### Scenario: delta writes only local files
- GIVEN a checked out branch with changes over `origin/UAT`
- WHEN `deploydeck delta --base UAT --json` runs
- THEN the outcome has `status: "delivered"`, `mode: "delta"`, `packageXmlPath` and `package`
- AND nothing was validated or pushed and the checked out branch is unchanged

### Requirement: Agent Commands Run The TUI's Model

An agent command that runs the flow (`plan`, `promote`, `resume`, `delta`, `validate`) SHALL run the `internal/app` `Model` with the same dependencies as the TUI and SHALL reach every state by feeding the model the message its screen's key produces. No promotion, delta or validation logic SHALL exist outside `internal/app`. The headless driver (`internal/headless`) SHALL execute the commands the model returns, batches concurrently and sequences in order, feed their messages back through `Update`, and return when the model reports that it waits for a key (`Model.Waiting`) and no command whose result the model still needs is running. The driver SHALL NOT read standard input, SHALL NOT render, and SHALL treat a quit command as the end of the run, never as a process exit. A tick that re-arms itself (the spinner, the cherry-pick re-poll) SHALL NOT keep the driver alive on a waiting model, and what such a tick starts on a waiting model SHALL NOT run after the driver has returned. Cancelling the context SHALL return the model as it stands with the context's error. A model that expects a result while no command is running SHALL end the drive with `headless: the flow expects a result but no command is running`.

#### Scenario: A headless run takes the TUI's path
- GIVEN an automatic target and a clean promotion
- WHEN `promote --yes` runs
- THEN the model goes through the same states, in the same order, as a TUI run whose plan was confirmed with `enter`

#### Scenario: A recurring tick does not keep the command alive
- GIVEN a run that stops on a cherry-pick conflict, whose screen re-polls the repository
- WHEN the model waits
- THEN the command returns and no re-poll runs afterwards

### Requirement: Selection As Flags

The choices the TUI asks for before the plan preview SHALL be flags. Without `--commits` the plan SHALL take the commits the selection screen preselects (neither merges nor already applied to the target). Commits SHALL be classified against the requested target. `plan` SHALL read the remote-tracking refs as they are and SHALL NOT fetch. A choice that cannot be made SHALL be an error outcome that leaves no effect:

| Condition | Error |
|---|---|
| A required flag is missing | `required flag --ticket not set` (or `--target`); both: `required flags --ticket, --target not set` |
| The target is not a configured branch | `unknown target "<B>"; valid targets: <list>` |
| The target has no sandbox | `target "<B>" has no sandbox configured; valid targets: <list>` |
| Several branches carry the ticket and `--source` is absent | `several source branches match ticket <T>: <a>, <b>; choose one with --source` |
| No branch carries the ticket | `no source branch found for ticket <T>` |
| `--source` is not a candidate | `source branch "<S>" is not a candidate for ticket <T>; candidates: <list>` |
| A commit reference matches nothing | `commit "<ref>" is not among the commits found for ticket <T>` |
| A commit prefix matches several commits | `commit prefix "<ref>" is ambiguous: it matches <shorts>` |
| A named commit is a merge or already applied | `commit "<ref>" cannot be selected: <reason>` |
| A blocking prerequisite fails | `blocking prerequisites: <check>: <detail>` (several joined with `; `) |

#### Scenario: Ambiguous source is an error
- GIVEN `feature/PROJ-1` and `hotfix/PROJ-1` both carry `PROJ-1`
- WHEN `plan --ticket PROJ-1 --target UAT` runs without `--source`
- THEN it fails with `several source branches match ticket PROJ-1: feature/PROJ-1, hotfix/PROJ-1; choose one with --source` and exit status 1

#### Scenario: Unknown target lists the valid ones
- GIVEN `UAT` is the only target with a sandbox
- WHEN `plan --ticket PROJ-1 --target QA` runs
- THEN it fails with `unknown target "QA"; valid targets: UAT`

### Requirement: Outcome

`plan`, `promote`, `resume`, `delta` and `validate` SHALL print one outcome, built from the model by a function that only reads it. With `--json` it SHALL be one JSON document on standard output, an error outcome included, and nothing else SHALL be written to standard output. Empty fields SHALL be omitted. The field names SHALL be stable: a field or a screen name MAY be added, never renamed.

| Field | Content |
|---|---|
| `status` | `planned`, `delivered`, `delivered_without_pr`, `held`, `validation_failed`, `canceled`, `aborted` or `error` |
| `ticket`, `target`, `org` | the ticket, the target branch and the sandbox alias |
| `promotionBranch` | the promotion branch, or the name it would get before it exists |
| `commits` | `sha`, `shortSha`, `subject` of each selected commit |
| `warnings` | the warnings of the plan and verification screens |
| `steps` | the nine steps of the progress timeline, each `label` and `status` (`done`, `running`, `pending`, `held`, `failed`) |
| `screen` | the stable name of the state the model stopped on |
| `holdReason` | why a held run waits |
| `allowedActions` | the actions `resume` accepts on this screen |
| `requires` | the flags of `resume` without which an allowed action is refused: `["--confirm-recreate"]` on a branch collision, `["--allow-unvalidated"]` on the push confirmation of a run with no successful validation; absent everywhere else |
| `conflictedFiles` | the unmerged paths of a cherry-pick conflict |
| `runId`, `jobId` | the run and its validation job |
| `prUrl`, `compareUrl` | the pull request, and the compare URL of the pushed branch |
| `reportPath` | the persisted deploy report |
| `branch` | the branch the command left the repository on |
| `error` | the error the screen shows, or why the command failed |
| `mode` | `delta` or `validate`; absent for a promotion |
| `packageXmlPath`, `destructiveChangesPath` | the generated manifests of a delta; the validated manifest of a validation |
| `package` | delta only: `types` and `destructiveTypes` (`name`, `members`), `sensitiveTypes`, `outsideSourceDirs`, `empty` |
| `validation` | validate only: `status`, `summary`, `hint`, the six counters, `componentFailures`, `testFailures`, `coverageWarnings`, `errorMessage`, `errorStatusCode`, `canceledBy`, `timedOut` |

The step labels SHALL be those of the timeline: `rama de promoción`, `cherry-picks`, `verificación`, `delta`, `package`, `cola de deploys`, `validación`, `push`, `PR`. A standalone outcome SHALL carry no `steps`, `holdReason`, `allowedActions` or `requires`.

Without `--json` the human form SHALL go to standard output; an error outcome SHALL instead be printed to standard error as `<command>: <error>`.

#### Scenario: Held outcome names the decision
- GIVEN a promotion that stops on a cherry-pick conflict in `a.cls`
- WHEN `promote --yes --json` returns
- THEN the outcome has `status: "held"`, `screen: "cherry_pick_conflict"`, `holdReason: "el cherry-pick tiene conflictos"`, `allowedActions: ["continue", "abort"]`, `conflictedFiles: ["a.cls"]` and a `runId`

#### Scenario: Error outcome is the only output
- GIVEN a sandbox alias the Salesforce CLI does not know
- WHEN `plan --json` runs
- THEN standard output is one JSON document with `status: "error"` and `error` starting with `blocking prerequisites:`, and standard error is empty

### Requirement: Outcome Status

The status SHALL be derived from the state the model stopped on:

| Status | When |
|---|---|
| `planned` | the plan preview |
| `delivered` | a pull request URL exists; a standalone delta reached its package; a standalone validation succeeded (`SucceededPartial` included, with the real status in `validation.status`) |
| `delivered_without_pr` | the branch was pushed and `gh` is not authenticated |
| `held` | any other screen that waits for a key |
| `validation_failed` | the validation ended failed, or the wait for it timed out |
| `canceled` | the validation was canceled |
| `aborted` | the cherry-pick was aborted, or `resume --action abort` gave up a branch collision |
| `error` | the error screen, a blocking prerequisite, a run that could not be rebuilt, a standalone delta or validation that could not start, or any refusal of the command |

#### Scenario: Pushed without gh
- GIVEN a run whose push finished and an unauthenticated `gh`
- WHEN the outcome is built
- THEN `status` is `delivered_without_pr` and the `PR` step is `pending`

### Requirement: Exit Status

The process exit status SHALL follow the outcome status: 0 for `planned` and `delivered`; 2 for `held`; 3 for `validation_failed`, `canceled` and `aborted`; 4 for `delivered_without_pr`; 1 for `error`. `runs list` and `runs show` SHALL exit 0, or 1 on error.

#### Scenario: Held exits 2
- GIVEN a promotion that stops on a branch collision
- WHEN `promote --yes` returns
- THEN the exit status is 2

#### Scenario: Aborted exits 3
- GIVEN a run held on a conflict
- WHEN `resume --run ID --action abort` returns
- THEN `status` is `aborted` and the exit status is 3

### Requirement: Never Interactive

An agent command SHALL NOT read standard input and SHALL NOT wait for a key. Where the TUI would wait for a decision the command SHALL exit with the held outcome. A flag error reported by the flag parser, and an error of a command's positional-argument check, SHALL be printed as the command's JSON failure document when `--json` is on the command line (before a `--` terminator): an error outcome for `plan`, `promote`, `resume`, `delta` and `validate`, and `{"error": "<message>"}` for the other commands. Without `--json` both SHALL be reported as before.

#### Scenario: Unknown flag with --json
- GIVEN `deploydeck plan --bogus --json`
- WHEN it runs
- THEN standard output is one error outcome with `status: "error"` and `error: "unknown flag: --bogus"`, and the exit status is 1

#### Scenario: Argument error with --json
- GIVEN `deploydeck plan extra --json`, `deploydeck runs show --json` or `deploydeck release status A B --json`
- WHEN it runs
- THEN standard output is one JSON document with the error (`unknown command "extra" for "deploydeck plan"`, `accepts 1 arg(s), received 0`, `accepts at most 1 arg(s), received 2`), standard error is empty and the exit status is 1

### Requirement: Promote Consent And Refusals

`--yes` SHALL be the confirmation of the plan: `promote` SHALL press the plan preview's confirmation and drive the model until it waits. Before the plan is confirmed, and therefore before any effect, `promote` SHALL refuse with an error outcome:

| Condition | Error |
|---|---|
| A run of the same ticket and target is mid cherry-pick or has a validation that has not finished | ``run <id> for ticket <T> and target <B> is in flight; resume it with `deploydeck resume --run <id>` `` |
| A cherry-pick is in progress in the repository | `a cherry-pick is in progress in the repository; resume or abort its run first` |
| The target's automation mode resolves to manual | `target "<B>" is manual (automation.mode); promote it from the TUI or set it to auto` |

`promote` SHALL never deploy.

#### Scenario: Manual target is refused
- GIVEN `automation.mode: manual`
- WHEN `promote --ticket PROJ-2 --target UAT --yes` runs
- THEN it fails with `target "UAT" is manual (automation.mode); promote it from the TUI or set it to auto`
- AND no branch and no run record were created

#### Scenario: Run in flight is refused
- GIVEN a run of `PROJ-1` to `UAT` stopped on a cherry-pick conflict
- WHEN `promote --ticket PROJ-1 --target UAT --yes` runs
- THEN it fails naming the run id and `deploydeck resume --run <id>`

### Requirement: Hold And Resume

A run that stops where the TUI waits for a person SHALL end the command with `status: "held"`, the reason, the allowed actions and the run id. `resume --run ID` SHALL rebuild the run on the screen it waits on (see the `run-resume` delta) and, with `--action`, apply that action through the screen's own key handler and drive the model until it waits again. An action SHALL press only keys of the screen it is applied to. Without `--action`, `resume` SHALL decide nothing and print the run's outcome.

A run whose validation job has not finished (the command that started it was cut off) SHALL be resumed by re-attaching to the job. `resume` SHALL leave the pilot of such a run paused, as on every rebuilt screen: without `--action` it SHALL only wait for the validation result and stop on the result screen, with no push, no pull request and no validation comment; with `--action` the action SHALL be applied to that result screen.

The allowed actions SHALL be exactly these, per screen:

| `screen` | Stops there when | `allowedActions` | Key pressed |
|---|---|---|---|
| `branch_collision` | the promotion branch exists locally or on origin | `reuse`, `recreate`, `abort` | `r`, `d`, `esc` |
| `cherry_pick_conflict` | a cherry-pick stopped on a conflict | `continue`, `abort` | `c`, `a` |
| `pick_verification` | a pilot hold, a configured stop or a resumed run | `continue` | `enter` |
| `delta_generation` | the delta generation failed | none | — |
| `package_review` | the package is empty and not overridden | `override` | `o` |
| `package_review` | any other hold | `continue` | `enter` |
| `queue_review` | the queue query failed, a configured stop or a resumed run | `continue` | `enter` |
| `validation_start` | the validation could not start | none | — |
| `succeeded` | the validation did not end in `Succeeded`, a configured stop or a resumed run | `continue` | `p` |
| `push_preparation`, push not done | the push failed, or the run validated nothing (`continue` then also needs `--allow-unvalidated`) | `continue` | `p` |
| `push_preparation`, pushed, no pull request, `gh` authenticated | the creation failed, a configured stop or a resumed run | `continue` | `g`, then the confirmation |
| `failed`, `canceled`, `aborted` | the run ended | none | — |

`continue` on the pull request confirmation SHALL answer the title question with the configured policy: the suggested title only under `automation.prTitle: ai`.

`holdReason` SHALL be the pilot's reason when the pilot paused on the screen, else the screen's own blocker: `la rama de promoción ya existe`, `el cherry-pick tiene conflictos`, `la generación del delta falló`, `la validación no pudo iniciarse`; else the checkpoint's blocker; else `el flujo espera una confirmación`. A resumed automatic run with no blocker on its screen SHALL report `run reanudado: confirma para continuar`. When the rebuilt screen has a blocker of its own, that blocker SHALL be the reason instead: a failed queue query, an empty package and a run with no successful validation are found again by the rebuild; a failed push (`el push falló`) and a failed pull request creation (`la creación del PR falló`) are read from the record (`run-persistence`, `blocker`).

`requires` SHALL list `--confirm-recreate` on a branch collision and `--allow-unvalidated` on the push confirmation of a run with no successful validation, and SHALL be absent on every other screen.

`resume` SHALL refuse, with an error outcome and no outward effect (on a run whose validation is in flight, an action the result screen does not allow is refused after the job's result was read, and the record keeps that result):

| Condition | Error |
|---|---|
| `--run` is missing | `required flag --run not set` |
| The action is not one of the five | `unknown action "<A>"; actions: continue, abort, reuse, recreate, override` |
| The run does not exist | `run <id> not found: <cause>` |
| The run is a standalone delta or validation, whatever its job is doing | `run <id> is a standalone <mode> run; it cannot be resumed` |
| The run is neither held nor in flight | `run <id> is not held: there is nothing to resume` |
| An action is given and the run's target now resolves to manual | `target "<B>" is manual (automation.mode); promote it from the TUI or set it to auto` |
| The screen does not offer the action | `action "<A>" is not allowed on the <screen> screen; allowed actions: <list>` |
| The screen offers no action | `action "<A>" is not allowed: the <screen> screen accepts no action` |
| `continue` on a push with no successful validation, without `--allow-unvalidated` | `action "continue" pushes the branch <branch>, which this run did not validate: confirm it with --allow-unvalidated` |
| The screen's key refused | `action "<A>" was refused: <the screen's notice>` |

After `resume --action abort` on a branch collision the outcome SHALL have `status: "aborted"`; the collision record SHALL be discarded and the branch and its pull request SHALL stay untouched.

#### Scenario: Resume without an action decides nothing
- GIVEN a run held on a conflict
- WHEN `resume --run ID --json` runs
- THEN the outcome is `held` with the same `screen` and `allowedActions`, the exit status is 2, and no key of the screen was pressed

#### Scenario: An action the screen does not offer
- GIVEN a run held on a conflict
- WHEN `resume --run ID --action reuse` runs
- THEN it fails with `action "reuse" is not allowed on the cherry_pick_conflict screen; allowed actions: continue, abort` and the run is unchanged

#### Scenario: override presses only the override key
- GIVEN an automatic run held on an empty package, with `queue` in `automation.stops`
- WHEN `resume --run ID --action override` runs
- THEN the package is accepted, the queue is queried and the run is held on `queue_review`

#### Scenario: A run held on the queue is resumed on the queue
- GIVEN a run whose hold point is `queue_review`
- WHEN `resume --run ID --action continue` runs
- THEN the action is applied to the queue review and the validation starts

#### Scenario: An interrupted validation waits for a decision
- GIVEN a `promote --yes` that was interrupted while its validation was running
- WHEN `resume --run ID` runs and the job ends in `Succeeded`
- THEN the outcome is `held` on `succeeded` with `allowedActions: ["continue"]`, and nothing was pushed
- AND WHEN `resume --run ID --action continue` runs
- THEN the run is delivered

#### Scenario: The hold reason survives the resume
- GIVEN a run held on `push_preparation` because the push failed
- WHEN `resume --run ID` runs
- THEN `holdReason` is `el push falló`

#### Scenario: An unvalidated push needs its flag
- GIVEN a run that reused a branch with nothing new to apply, held on `push_preparation` with `requires: ["--allow-unvalidated"]`
- WHEN `resume --run ID --action continue` runs
- THEN it fails with `action "continue" pushes the branch deploy/PROJ-1-to-UAT, which this run did not validate: confirm it with --allow-unvalidated` and nothing is pushed
- AND WHEN it runs again with `--allow-unvalidated`
- THEN the branch is pushed

#### Scenario: A target that became manual takes no action
- GIVEN a held run whose target now resolves to manual
- WHEN `resume --run ID --action continue` runs
- THEN it fails with the manual-target error and the run and the repository are unchanged
- AND WHEN `resume --run ID` runs
- THEN the run's outcome is printed

#### Scenario: A standalone run is not resumed
- GIVEN the run of a `delta` or of a `validate`
- WHEN `resume --run ID` runs, with or without `--action`
- THEN it fails with `run <id> is a standalone <mode> run; it cannot be resumed`, exit status 1

### Requirement: Conflict Resolution By The Agent

On a cherry-pick conflict the command SHALL exit held with `conflictedFiles`, leaving the cherry-pick in progress on the promotion branch. The agent resolves the files in the repository and stages them. `resume --action continue` SHALL be refused, by the rule that enables the TUI's continue key, while a file is unmerged or carries conflict markers, with `action "continue" was refused: continuar está deshabilitado: resuelve todos los conflictos primero`. Once accepted, the run SHALL go on as an automatic run does after a conflict: to the next conflict, to the next hold or to the pull request. `resume --action abort` SHALL abort the cherry-pick and mark the run aborted; the promotion branch SHALL be left in place.

#### Scenario: Continue over unresolved files is refused
- GIVEN a run held on a conflict whose file is still unmerged
- WHEN `resume --run ID --action continue` runs
- THEN it fails with the refusal above, exit status 1, and the cherry-pick is still in progress

#### Scenario: Continue after resolving
- GIVEN the conflicted file was edited and staged with `git add`
- WHEN `resume --run ID --action continue` runs
- THEN the remaining commits are picked and the run goes on to its next stop

### Requirement: Recreate Needs Its Own Flag

`resume --action recreate` deletes the existing promotion branch, locally and on origin, which closes its pull request. It SHALL be refused without `--confirm-recreate`, with `action "recreate" deletes the branch <branch> and closes its PR: confirm it with --confirm-recreate` and no effect. A branch collision's outcome SHALL name the flag in `requires`. When the repository is on the branch to delete, where a held run leaves it, recreate SHALL first check out the branch the run started on (see `promotion-branch`).

#### Scenario: recreate without the flag
- GIVEN a run held on a branch collision for `deploy/PROJ-1-to-UAT`
- WHEN `resume --run ID --action recreate` runs
- THEN it fails with `action "recreate" deletes the branch deploy/PROJ-1-to-UAT and closes its PR: confirm it with --confirm-recreate` and the branch is untouched

### Requirement: No Deploy And No Typed Confirmation

No agent command and no action SHALL reach the quick deploy, the cancellation of a validation, or the deletion of a run's branch behind a typed confirmation (`DESPLEGAR`, `CANCELAR`, `BORRAR`). No key that leads to those screens SHALL be pressed by an action.

#### Scenario: No action deploys
- GIVEN a delivered run on an ungated target
- WHEN any `resume --action` is applied to it
- THEN no `sf project deploy quick` runs

### Requirement: One Command At A Time

A command that runs the flow SHALL hold the instance lock of the `prereq-check` capability (`.deploydeck/lock`) while it runs and SHALL release it on every exit path, including an error and an interrupt. A command that finds the lock held SHALL fail with an error outcome whose `error` is `blocking prerequisites: instance lock: prereq: another instance is active: <process> (pid <n>)`. This includes `plan`, and an open TUI holds the same lock.

#### Scenario: Second command is refused
- GIVEN a `promote` running in a repository
- WHEN a second agent command that runs the flow starts in the same repository
- THEN it fails naming the lock's owner, and the first command is unaffected

#### Scenario: The lock is released after an interrupt
- GIVEN a `promote` interrupted with SIGINT
- WHEN it exits
- THEN its outcome is an error starting with `interrupted:`, ending with `(run <id>)` when a run exists, and `.deploydeck/lock` is gone

### Requirement: Working Tree Of A Headless Run

A headless command SHALL NOT run the TUI's quit command. While a run is held the repository SHALL stay as the run left it: on the promotion branch, or, for a branch collision, on the branch that was checked out. When a run ends (`delivered`, `delivered_without_pr`, `validation_failed`, `canceled`, `aborted`) the command SHALL check out the branch that was checked out when the run started (`originalBranch` in the record), under the guard the TUI's quit uses: not during a cherry-pick, not when that branch is unknown, detached or gone. `branch` in the outcome SHALL be the branch the repository was left on.

Uncommitted changes SHALL block `plan`, `promote`, `delta`, `validate` and `resume` through the working-tree prerequisite, with one exception: while a cherry-pick is in progress, changes (staged or not) SHALL be accepted only in the files the commit being picked touches. Any other changed tracked file SHALL refuse the command with `uncommitted changes outside the cherry-pick in progress: <files>; commit, stash or discard them first`.

#### Scenario: Held run keeps its branch
- GIVEN a promotion started on `main` that stops on a conflict
- WHEN `promote --yes` returns
- THEN `branch` is the promotion branch and the cherry-pick is in progress

#### Scenario: Ended run gives the branch back
- GIVEN that run
- WHEN `resume --run ID --action abort` returns
- THEN `branch` is `main`

#### Scenario: Stray change during a conflict
- GIVEN a run held on a conflict in `a.cls` and an edited `deploydeck.yaml`
- WHEN `resume --run ID --action continue` runs
- THEN it fails with `uncommitted changes outside the cherry-pick in progress: deploydeck.yaml; commit, stash or discard them first`

### Requirement: Standalone Delta And Validation Outcomes

`delta` SHALL end with `status: "delivered"` when the package was generated, an empty one included, and SHALL report `packageXmlPath`, `destructiveChangesPath` when the delta has one, and `package`. `validate` SHALL wait for the job and end with `delivered` when it succeeded, `validation_failed` or `canceled` otherwise, with `jobId`, `reportPath` and `validation`. A delta that failed, or a validation that could not start, SHALL be an error outcome; for the validation `reportPath` SHALL be the persisted raw answer of the failed launch when there is one. An interrupt SHALL stop the wait, not the job. Both SHALL leave the checked out branch as it is.

| Condition | Error |
|---|---|
| `--base` missing | `required flag --base not set` |
| The base is not a branch | `unknown base branch "<B>": it is neither a local branch nor a branch of origin` |
| `--manifest` or `--target` missing | `required flag --manifest not set` (or `--target`); both: `required flags --manifest, --target not set` |
| The manifest is rejected by the screen's pre-check | `manifest "<path>" was not accepted: <the screen's notice>` |

#### Scenario: Empty delta is delivered
- GIVEN `HEAD` equal to `origin/UAT`
- WHEN `delta --base UAT --json` runs
- THEN `status` is `delivered` and `package.empty` is `true`

#### Scenario: Failed standalone validation
- GIVEN a manifest whose validation fails a test
- WHEN `validate --manifest P --target UAT --json` runs
- THEN `status` is `validation_failed`, the exit status is 3, and `validation.testFailures` lists the test

### Requirement: Run Listing And Detail

`runs list` SHALL print every run under `.deploydeck/runs/`, newest first; with `--json` the document SHALL be `{"runs": [...]}`. `runs show ID` SHALL print one run. Both SHALL be read-only and SHALL NOT take the instance lock. Each run SHALL carry `id`, `ticket`, `target`, `org`, `mode` (`promotion`, `delta` or `validate`; a record without a mode is `promotion`), `status` (the validation job's last known status, as Salesforce names it), `phase`, `holdPoint`, `jobId`, `prUrl`, `createdAt`, `updatedAt` (UTC) and `auto`. `runs show` SHALL add `commits` (`sha`, `subject`), `reportPath` and `report` (the summary of the latest persisted report that parses, with the fields of `validation`). A failure with `--json` SHALL be `{"error": "<message>"}` on standard output, nothing on standard error, and exit status 1.

#### Scenario: Unknown run
- GIVEN no run `nope`
- WHEN `runs show nope --json` runs
- THEN standard output is `{"error": "runs show: run \"nope\" not found"}` and the exit status is 1

#### Scenario: No runs
- GIVEN an empty run store
- WHEN `runs list` runs
- THEN it prints `No runs.`, and with `--json` it prints `{"runs": []}`

## MODIFIED Requirements

None.

## REMOVED Requirements

None.
