# Delta for Deploy Queue

The queue review keeps its screen and its content. What changes is who confirms it: the user in manual mode, the pilot of the `auto-promotion` capability in automatic mode.

## ADDED Requirements

None.

## MODIFIED Requirements

### Requirement: QueueReview Is A Real Stop Between Package Confirm And Validation Start

The system SHALL present a `QueueReview` screen after package confirmation and before validation start, showing each queued job's user, status, creation date, progress, and elapsed time. In manual mode the screen SHALL wait for the user's confirmation before the validation starts. In automatic mode the screen SHALL still be entered and its query SHALL still run; once the query succeeds the validation SHALL start with no key pressed, unless `queue` is listed in `automation.stops`, in which case the screen SHALL wait for the user as in manual mode. A generic query failure SHALL keep an automatic run on the screen with the reason `no se pudo consultar la cola de deploys`; when the user retries and the query succeeds, the validation SHALL start with no further key. For a queued entry that reports an error — `ErrorMessage` or `ErrorStatusCode` non-empty, e.g. an `InProgress` deploy that is failing while still occupying the active queue — it SHALL additionally show that error detail, with `StateDetail` rendered as context when present. The queue query remains scoped to the ACTIVE queue (`Pending`/`InProgress`): terminal `Failed` jobs are structurally not part of this view, and progress-only `StateDetail` display for non-errored entries is out of scope (live-progress UX, not an error gap).
(Previously: the screen always waited for the user's confirmation.)

#### Scenario: QueueReview shows queue details per job
- GIVEN the queue query succeeds with jobs present
- WHEN `QueueReview` renders
- THEN each job shows user, status, date, progress, and elapsed time (HU-009)

#### Scenario: Manual run waits on the queue
- GIVEN a manual run whose queue query succeeded
- WHEN the result lands
- THEN the flow stays on `QueueReview` until the user confirms

#### Scenario: Automatic run continues after a successful query
- GIVEN an automatic run with no `queue` stop
- WHEN the queue query succeeds
- THEN the validation starts with no key pressed

#### Scenario: Configured queue stop waits for the user
- GIVEN an automatic run with `automation.stops: [queue]`
- WHEN the queue query succeeds
- THEN the flow stays on `QueueReview` with `automático en pausa: parada configurada en automation.stops` until the user confirms

#### Scenario: Failed query holds an automatic run until it is retried
- GIVEN an automatic run whose queue query failed for a reason unrelated to permissions
- WHEN the result lands
- THEN the flow stays on `QueueReview` with `automático en pausa: no se pudo consultar la cola de deploys`
- AND WHEN the user retries and the query succeeds
- THEN the validation starts with no further key

#### Scenario: Own job is highlighted with approximate position
- GIVEN the current run's job is present in the queue
- WHEN `QueueReview` renders
- THEN the own job is highlighted and shows its approximate queue position (HU-009)

#### Scenario: Own job absent lists the rest without highlight
- GIVEN the current run's job is NOT present in the queue
- WHEN `QueueReview` renders
- THEN the rest of the queue is listed without an own-job highlight (HU-009)

#### Scenario: Empty queue shows a clear empty state
- GIVEN no `Pending` or `InProgress` jobs exist
- WHEN `QueueReview` renders
- THEN a clear empty-state message is shown (HU-009)

#### Scenario: Erroring queue entry shows its error detail
- GIVEN a queue record has `Status` = `InProgress` with `ErrorMessage` (or `ErrorStatusCode`) populated — a deploy failing while still in the active queue
- WHEN `QueueReview` renders that row
- THEN the row shows the job's error detail

#### Scenario: Erroring entry renders StateDetail as context
- GIVEN a queue record has `ErrorMessage` populated and a non-empty `StateDetail`
- WHEN `QueueReview` renders that row
- THEN the row shows the error detail with the `StateDetail` value as context

#### Scenario: Non-errored entry shows no StateDetail line
- GIVEN a queue record has `Status` = `InProgress`, a non-empty `StateDetail`, and empty `ErrorMessage`/`ErrorStatusCode`
- WHEN `QueueReview` renders that row
- THEN no error-detail or StateDetail line is rendered (progress-only display is out of scope)

## REMOVED Requirements

None.
