# Delta for Run Persistence

The run record gains what is needed to rebuild a run, from another process, on the screen where it stopped (HU-025). Every new field is optional, so a record written before this change loads and behaves as before.

## ADDED Requirements

### Requirement: Hold State Recorded On The Run

The `Record` SHALL grow additively, with NO `SchemaVersion` bump and every field `omitempty`, with:

| Field | JSON | Content |
|---|---|---|
| `HoldPoint` | `holdPoint` | the screen the run waits on, in the vocabulary of the outcome's `screen` (`agent-cli`); empty while the run moves and once it ended |
| `SourceBranch` | `sourceBranch` | the branch the commits were selected from |
| `CommitSubjects` | `commitSubjects` | the subjects of `Commits`, index by index |
| `Reused` | `reused` | the promotion branch already existed and was appended to |
| `Pushed` | `pushed` | this run pushed the promotion branch |
| `EmptyOverride` | `emptyOverride` | the user accepted validating an empty package |
| `PackageXMLPath`, `DestructiveChangesPath` | `packageXmlPath`, `destructiveChangesPath` | the generated delta |
| `OriginalBranch` | `originalBranch` | the branch checked out when the run started |
| `BranchHead` | `branchHead` | the commit the promotion branch pointed at the last time the run came to rest, or when its validation was launched |
| `Blocker` | `blocker` | what held the run on its push or pull request screen that a rebuild cannot find again: `push_failed`, `pr_failed`, or `not_validated` (a reuse with nothing new validated nothing) |

The hold state SHALL be written each time a promotion run comes to rest on a screen that waits for the user: `branch_collision`, `cherry_pick_conflict`, `pick_verification`, `delta_generation` (only after a failed generation), `package_review`, `queue_review`, `validation_start` (only after a failed launch), `succeeded`, `failed` (not after a poll timeout, whose job is still running), `canceled` (only when Salesforce reports the job canceled) and `push_preparation` (while no pull request exists). When a validation is launched for a promotion run, `BranchHead` SHALL be written with the job id. `Blocker` SHALL be written with the hold state and SHALL follow the screen: it is cleared when the retried push or pull request creation succeeds. `HoldPoint`, `BranchHead` and `Blocker` SHALL be cleared when the run ends: the pull request exists, the cherry-pick was aborted, or the user confirmed the cancellation of the validation. The record SHALL be rewritten only when what it says would change, and a write that failed SHALL be tried again on the next message. A standalone run SHALL record no hold state.

A run started while `HEAD` is on the promotion branch of a held run SHALL record that run's `OriginalBranch` as its own.

#### Scenario: A record without the fields loads unchanged
- GIVEN a `run.json` written before these fields existed
- WHEN it is loaded
- THEN it loads without error, the fields are zero-valued and the run is resumable only as it was before

#### Scenario: The hold point follows the run
- GIVEN an automatic run that stops on an empty package
- WHEN the model comes to rest
- THEN the record has `holdPoint: "package_review"` and the branch head
- AND WHEN the pull request is created
- THEN `holdPoint` and `branchHead` are absent

#### Scenario: A user-confirmed cancel ends the run
- GIVEN a run whose validation the user canceled
- WHEN the canceled screen is shown
- THEN the record has no `holdPoint`

### Requirement: Collision Record And Discard

A promotion that stops on a branch collision SHALL get a run record with `holdPoint: "branch_collision"`, no phase, and the head of the branch it collided with, so the collision can be resumed. A collision record left by an earlier session for the same branch SHALL be replaced, not added to. The record SHALL become the run's own when the branch is recreated, or when it is reused and no prior run of the branch exists (with nothing new to apply it then gets phase `done`). It SHALL be discarded when the collision is cancelled, or when a reuse, with or without new commits, hands the run to the prior run's record (see "Incremental Append Mutates The Same Run Record In Place").

`Writer.Discard(runID)` SHALL delete the record of a run that never went past its collision and SHALL refuse, leaving it untouched, any record that has a job id, a phase, a pull request URL, a mode or a status, or any file next to `run.json`.

#### Scenario: Cancelling the collision leaves no run
- GIVEN a run held on a branch collision
- WHEN the collision is cancelled
- THEN its record no longer exists

#### Scenario: A second collision replaces the leftover record
- GIVEN a collision record for `deploy/PROJ-1-to-UAT` left by a session that quit
- WHEN a new promotion collides with the same branch
- THEN one collision record exists for that branch

#### Scenario: Discard refuses a real run
- GIVEN a record with a phase
- WHEN `Discard` is called
- THEN it fails and the record is unchanged

## MODIFIED Requirements

### Requirement: Incremental Append Mutates The Same Run Record In Place

When commits are appended to an existing promotion branch via reuse-on-collision, the system SHALL locate the prior run record for that branch and SHALL mutate it in place — extending `Commits` and `CommitSubjects`, bumping `PickTotal` and `UpdatedAt` — rather than creating a new run record. `CreatedAt` and the run's identity (`RunID`) SHALL be preserved unchanged, and `SourceRunID` SHALL NOT be set by this mutation. A record that only records a branch collision (no phase, no job id, no pull request URL) SHALL NOT be taken for the prior run of its branch. When a prior run exists, the collision record of the reusing run SHALL be discarded and the prior record SHALL become the run's record: its `HoldPoint` and `BranchHead` SHALL be cleared, `Reused` set, and its `OriginalBranch` kept when it has one. This SHALL also hold for a reuse with nothing new to apply: the prior record then keeps its `Commits`, rests on the push confirmation with `blocker: "not_validated"` (its earlier job is not this reuse's validation), and is the one record the delivery is written to, so the branch cannot be delivered twice.
(Previously: any record of the branch could be taken for the prior run, and the record carried no hold state.)

#### Scenario: Reuse appends to the existing run record
- GIVEN a prior run record exists for the deploy branch being reused
- WHEN new commits are cherry-picked onto the reused branch
- THEN the same `RunID`'s record is updated with the extended `Commits`, a bumped `PickTotal`, and a bumped `UpdatedAt`

#### Scenario: CreatedAt and RunID survive the increment
- GIVEN a run record is incrementally appended
- WHEN the update is persisted
- THEN `CreatedAt` and `RunID` remain unchanged from the original run

#### Scenario: Increment does not set SourceRunID
- GIVEN a run record is incrementally appended after branch reuse
- WHEN the update is persisted
- THEN `SourceRunID` is not set, since the increment targets the same branch rather than a cross-environment re-promotion

#### Scenario: Prior-slice run.json still loads after an in-place mutation
- GIVEN a run record written before an increment occurred
- WHEN it is reloaded after being mutated in place
- THEN it loads without error and reflects the extended commit set

#### Scenario: A bare collision record is not the prior run
- GIVEN the only other record of the branch is a collision record left by a session that quit
- WHEN the branch is reused
- THEN that record is not extended and no commit is duplicated

#### Scenario: A reuse with nothing new extends the prior run
- GIVEN a run held on a collision and a prior run of the same branch held on `succeeded`
- WHEN the collision is answered with reuse and every commit is already on the branch
- THEN the collision record is discarded and the prior record is held on `push_preparation` with `blocker: "not_validated"`
- AND WHEN the push and the pull request are done
- THEN the prior record carries the pull request URL and is no longer held

#### Scenario: The prior run takes over a reuse that came from a collision
- GIVEN a run held on a collision and a prior run of the same branch whose record has `originalBranch: "main"`
- WHEN the collision is answered with reuse and there are new commits
- THEN the collision record is discarded, the prior record is the run's record and its `originalBranch` is still `main`

## REMOVED Requirements

None.
