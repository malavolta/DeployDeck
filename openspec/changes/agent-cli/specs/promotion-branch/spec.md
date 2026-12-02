# Delta for Promotion Branch

A branch collision can be left and answered later, from the run history or with `deploydeck resume` (HU-025).

## ADDED Requirements

None.

## MODIFIED Requirements

### Requirement: Existing Temp Branch Collision Handling

The system SHALL prompt the user to choose among reuse & append, delete & recreate, or cancel when the temp branch name already exists locally or remotely, and SHALL NOT dead-end into an unrecoverable error. A promotion that stops on the collision SHALL be recorded as a run held on `branch_collision` (see `run-persistence` "Collision Record And Discard"), so the choice can be made after the process has exited. Resuming that run SHALL show the collision again without trying to create the branch; when the branch exists neither locally nor on origin any more, or no longer points at the commit recorded at the collision, the resume SHALL be refused. Cancel SHALL discard the record and leave the branch and its pull request untouched. Delete & recreate SHALL work when the branch to delete is the one checked out, which is where a held run leaves the repository: it SHALL first check out the branch the run started on, in the TUI and through `resume --action recreate`.
(Previously: the collision existed only on screen and was lost when the process exited.)

#### Scenario: Existing branch offers reuse, recreate, or cancel
- GIVEN a branch with the target name already exists locally or in `origin`
- WHEN creation is attempted
- THEN the user is prompted to choose reuse & append, delete & recreate, or cancel

#### Scenario: Collision never dead-ends silently
- GIVEN a branch collision is detected
- WHEN the collision prompt is shown
- THEN the flow always presents an actionable choice, never a terminal error with no path forward

#### Scenario: The collision is answered from another process
- GIVEN a promotion that stopped on a collision and whose process exited
- WHEN its run is resumed
- THEN the collision prompt is shown with the same three choices and nothing was created

#### Scenario: Recreate from the branch a held run left checked out
- GIVEN a held run that left the repository on `deploy/PROJ-1-to-UAT`, and a new promotion of the same ticket and target stopped on the collision
- WHEN delete & recreate is chosen
- THEN the branch the held run started on is checked out, the promotion branch is deleted and created again, and the run goes on

#### Scenario: The branch disappeared meanwhile
- GIVEN a run held on a collision whose branch was deleted locally and on origin
- WHEN it is resumed
- THEN the resume is refused and no branch is created

## REMOVED Requirements

None.
