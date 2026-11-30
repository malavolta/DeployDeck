# Delta for AI PR Summary

The previous text said the suggestion is requested only on an explicit key press and never after the push. The implementation (`onPrepDone`, `internal/app/update.go`) already requested it on reaching `pushReady`. This delta states the implemented behavior and adds the automatic mode of the `auto-promotion` capability. The Purpose words "on-demand, and never auto-submitted" read, after this change, "requested on reaching `pushReady`, and never submitted in manual mode without the explicit accept".

## ADDED Requirements

None.

## MODIFIED Requirements

### Requirement: On-Demand Suggestion Generation

The system SHALL compose a PR title/description suggestion from the ticket's commit subjects and the `PackageSummary` counts already on `Model`. WHEN AI is configured, the request SHALL be made as follows:

- Manual mode: proactively on reaching `pushReady`, when no suggestion is held or in flight and no open PR was found for a reused branch; and on the user's request key at `pushReady` when none is held or in flight. The suggestion SHALL NOT be accepted without the explicit accept action.
- Automatic mode with `automation.prTitle: formula`, while the pilot is engaged: no request is made.
- Automatic mode with `automation.prTitle: ai`: the request is made on reaching `pushReady` and the PR is not created while it is in flight.

(Previously: generated ONLY in response to an explicit user keypress at `pushReady`, never automatically after push.)

#### Scenario: Explicit keypress triggers generation
- GIVEN AI is configured and reachable, and no suggestion is held or in flight
- WHEN the user explicitly requests a suggestion at `pushReady`
- THEN a title and description are generated from the commit subjects and
  metadata-delta counts

#### Scenario: Manual mode requests the suggestion after the push
- GIVEN a manual run with AI configured whose push just completed
- WHEN `pushReady` is reached
- THEN one generation request is made with no key pressed, and its result is shown unaccepted

#### Scenario: Formula policy makes no request
- GIVEN an automatic run with `automation.prTitle: formula` and AI configured
- WHEN `pushReady` is reached
- THEN no generation request is made

#### Scenario: Ai policy requests and waits
- GIVEN an automatic run with `automation.prTitle: ai`
- WHEN `pushReady` is reached
- THEN one generation request is made and no PR is created while it is in flight

### Requirement: Explicit Accept Overrides Only The PR-Creation Title Source

In manual mode the system SHALL require a distinct explicit accept action, separate from
the request action, before an AI-suggested title is used. In automatic mode with `automation.prTitle: ai`, a suggestion that is ready when the PR is created SHALL be used without an accept key; a failed request SHALL leave `github.SuggestedTitle` as the title source. In both modes the system SHALL apply
an accepted title ONLY to the `gh pr create --title` argument's source.
(Previously: the explicit accept action was required in every case.)

#### Scenario: Accepting overrides the PR-creation title source
- GIVEN a suggestion has been generated
- WHEN the user explicitly accepts it
- THEN the accepted title becomes the source for `gh pr create --title`

#### Scenario: Ignoring the suggestion keeps the formula title
- GIVEN a manual run where a suggestion has been generated but not accepted
- WHEN the user proceeds without accepting
- THEN `github.SuggestedTitle` remains the title source

#### Scenario: Ai policy uses the suggestion
- GIVEN an automatic run with `automation.prTitle: ai` whose suggestion arrived
- WHEN the PR is created
- THEN `gh pr create --title` receives the suggested title

#### Scenario: Ai policy falls back to the formula title
- GIVEN an automatic run with `automation.prTitle: ai` whose request failed
- WHEN the PR is created
- THEN `gh pr create --title` receives `github.SuggestedTitle`

### Requirement: Suggestion Is Never Auto-Submitted

In manual mode the system MUST NOT create or submit a PR using an AI-suggested title
without both the explicit accept action and the pre-existing explicit
PR-creation confirmation gate. In automatic mode the system MUST NOT submit an AI-suggested title unless `automation.prTitle` is `ai`; under that policy the plan confirmation is the consent for the PR and for its title source.
(Previously: both explicit actions were required in every case.)

#### Scenario: Accepted suggestion still requires PR-creation confirmation
- GIVEN a manual run where the user has explicitly accepted an AI-suggested title
- WHEN PR creation has not yet been explicitly confirmed
- THEN no PR is created

#### Scenario: Formula policy never submits a suggestion
- GIVEN an automatic run with `automation.prTitle: formula`
- WHEN the pilot creates the PR
- THEN the title is `github.SuggestedTitle`

## REMOVED Requirements

None.
