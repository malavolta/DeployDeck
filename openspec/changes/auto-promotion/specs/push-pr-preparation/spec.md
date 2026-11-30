# Delta for Push And PR Preparation

The explicit confirmations of push and PR creation apply to manual mode. In automatic mode (`auto-promotion` capability) the plan confirmation is the consent for both. The Purpose sentence "Push and PR creation always require explicit user confirmation" reads, after this change, "require explicit user confirmation in manual mode; in automatic mode the plan confirmation covers both".

## ADDED Requirements

### Requirement: Automatic Run Without gh Is Shown As Delivered Without A PR

When an automatic run reaches the PR data and `gh` is absent, present-unauthenticated or timed-out, the screen SHALL show `Entregado sin PR: gh no está autenticado; abre el PR desde la URL de comparación.` above the compare-URL block, and SHALL create no PR. The compare-URL block itself is unchanged. A manual run SHALL NOT show the line.

#### Scenario: Automatic run without an authenticated gh
- GIVEN an automatic run whose push finished and `gh` is present-unauthenticated
- WHEN the PR screen renders
- THEN it shows the delivered-without-PR line and the compare URL, and no `gh pr create` ran

#### Scenario: Manual run without an authenticated gh
- GIVEN a manual run whose push finished and `gh` is present-unauthenticated
- WHEN the PR screen renders
- THEN the delivered-without-PR line is absent and the screen is byte-identical to the previous one

## MODIFIED Requirements

### Requirement: Explicit-Confirm Push Execution

The system SHALL show the push command before running it. In manual mode it SHALL execute `git push -u origin <deploy-branch>` only after explicit user confirmation on the push-preparation screen. In automatic mode the plan confirmation is the consent: the system SHALL execute the same command with no further key, and only when a validation of the same run ended in `Succeeded`, no previous push of the run failed and the `push` checkpoint is not a configured stop. In every other automatic case the push SHALL wait for the user's `p`.
(Previously: the push always required its own explicit confirmation.)

#### Scenario: Confirmed push runs with upstream tracking
- GIVEN a manual run on the push-preparation screen
- WHEN the user explicitly confirms push (HU-014 AC3)
- THEN `git push -u origin <deploy-branch>` runs against `origin`

#### Scenario: Manual run does not push without the key
- GIVEN a manual run whose validation ended in `Succeeded`
- WHEN the success screen and the push-preparation screen are reached
- THEN no push runs until the user presses `p` on each

#### Scenario: Automatic run pushes after a Succeeded validation
- GIVEN an automatic run whose validation ended in `Succeeded`
- WHEN the success screen is reached
- THEN `git push -u origin <deploy-branch>` runs once with no key pressed

#### Scenario: Automatic run does not push a partial or missing validation
- GIVEN an automatic run whose validation ended in `SucceededPartial`, or that has no validation of its own
- WHEN the success screen or the push confirmation is reached
- THEN no push runs until the user presses `p`

### Requirement: On-Demand AI Suggestion Affordance At pushReady

The system SHALL offer a request action at `pushReady`, available ONLY when AI is configured, that asks the `ai-pr-summary` capability for a title/description suggestion, and SHALL offer a distinct explicit accept action; the system SHALL NOT show this affordance when no `ai` configuration is present. In manual mode, WHEN AI is configured, the system SHALL also request the suggestion on reaching `pushReady` without a key press, and SHALL NOT accept it without the explicit accept action. In automatic mode the request and the acceptance follow the PR title policy of the `auto-promotion` capability.
(Previously: the affordance MUST NOT trigger AI generation automatically after push. The implementation already requested it on reaching `pushReady`.)

#### Scenario: No ai config leaves pushReady unchanged
- GIVEN no `ai` configuration block is present
- WHEN the user reaches `pushReady`
- THEN no AI-suggestion affordance is shown and the screen matches the
  pre-existing `pushReady` behavior

#### Scenario: Reaching pushReady in manual mode requests a suggestion
- GIVEN a manual run, AI configured and the endpoint reachable
- WHEN `pushReady` is reached
- THEN a title/description suggestion is requested and shown for review, and it is not accepted

#### Scenario: Explicit request at pushReady produces a suggestion
- GIVEN AI is configured, the endpoint is reachable and no suggestion is held or pending
- WHEN the user presses the AI-suggestion request key at `pushReady`
- THEN a title/description suggestion is generated and shown for review

#### Scenario: Ignoring the suggestion keeps the formula title
- GIVEN a suggestion has been generated but not accepted
- WHEN the user proceeds to PR creation without accepting it
- THEN `github.SuggestedTitle` remains the title source

#### Scenario: Unreachable endpoint at pushReady degrades silently
- GIVEN AI is configured but the endpoint is unreachable
- WHEN a suggestion is requested at `pushReady`
- THEN no suggestion is shown, no error is surfaced, and the screen
  continues to offer PR creation via `github.SuggestedTitle`

### Requirement: PR Creation Requires Explicit Confirmation And Records The URL

When `gh` is present-authenticated, the system SHALL first check whether an open PR already exists for the deploy branch; if one is open, the system SHALL skip `gh pr create` and instead show/report the existing PR URL (the confirmed push still updates that PR). Otherwise the system SHALL offer
`gh pr create --base <target> --head <deploy> --title "..."`, using
`github.SuggestedTitle` as the title source by default, or the
AI-suggested title ONLY when the user has explicitly accepted it
(`ai-pr-summary` capability) or, in automatic mode, when the PR title policy
is `ai` and a suggestion is ready (`auto-promotion` capability); the system
SHALL show the command before running it. In manual mode it SHALL run it only
after explicit confirmation. In automatic mode the plan confirmation is the
consent: the system SHALL run it with no further key, once, unless the `pr`
checkpoint is a configured stop or a previous creation of the run failed, in
which case it SHALL wait for the user. On success the system SHALL show
and persist the resulting PR URL. The submitted body SHALL always end with
the visible `Created with DeployDeck v<version>` footer and the invisible
signed marker (`pr-provenance` capability), on BOTH the AI-accepted and
non-AI paths; on the non-AI path, a body consisting of the footer and
marker only is the accepted default. If the body already contains a
deploydeck marker (e.g. an AI-generated description echoed a prior marker
verbatim), that pre-existing marker is stripped before the genuine
footer+marker is appended, so exactly one — genuine — marker ever ships.
EXCEPTION: when `owner/repo` cannot be
derived from the origin remote URL (a signature payload cannot be built),
the body SHALL end with the visible footer only and NO marker — the system
SHALL never write a marker whose signature could not be bound to the
repository. The marker is written once, at the PR's original creation, and
is NOT refreshed or reappended by later pushes to an already-open PR.
(Previously: PR creation always required its own explicit confirmation, and the AI title was used only after an explicit accept.)

#### Scenario: Authenticated gh with confirmation creates the PR
- GIVEN a manual run, `gh` is present-authenticated and no PR is already open for the deploy branch
- WHEN the user explicitly confirms PR creation (HU-014 AC5)
- THEN `gh pr create` runs and the resulting URL is shown and recorded on
  the run

#### Scenario: No PR is created without explicit confirmation
- GIVEN a manual run, `gh` is present-authenticated, no PR is already open, and PR data is shown
- WHEN the user does not explicitly confirm
- THEN no PR is created

#### Scenario: Automatic run creates the PR once with no key
- GIVEN an automatic run, `gh` is present-authenticated and no PR is already open for the deploy branch
- WHEN the push finishes
- THEN `gh pr create` runs exactly once with no key pressed and the resulting URL is shown and recorded on the run

#### Scenario: Automatic run does not retry a failed creation
- GIVEN an automatic run whose `gh pr create` failed
- WHEN the failure lands
- THEN no second creation runs until the user asks for it

#### Scenario: Explicitly accepted AI title is used as the PR-creation title source
- GIVEN `gh` is present-authenticated, no PR is already open, and the user has explicitly accepted
  an AI-suggested title at `pushReady`
- WHEN the user explicitly confirms PR creation
- THEN `gh pr create --title` uses the accepted AI title instead of
  `github.SuggestedTitle`

#### Scenario: Open PR already exists for the branch
- GIVEN `gh` is present-authenticated and an open PR is already reported for the deploy branch
- WHEN push completes
- THEN PR creation is skipped, the existing PR URL is shown, and the confirmed push has updated that PR

#### Scenario: PR lookup itself unavailable degrades to manual flow
- GIVEN `gh` is absent, present-unauthenticated, or timed-out
- WHEN the system would otherwise check for an existing open PR
- THEN the check is skipped and the flow degrades to the existing manual
  push+confirm compare-URL behavior

#### Scenario: AI-accepted body gains footer and marker
- GIVEN the user has explicitly accepted an AI-suggested description at `pushReady`
- WHEN the user explicitly confirms PR creation
- THEN the submitted body is the accepted AI description followed by the
  visible footer and the invisible signed marker

#### Scenario: Non-AI path submits a footer-and-marker-only body
- GIVEN the user has not accepted an AI-suggested description
- WHEN the user explicitly confirms PR creation
- THEN the submitted body consists only of the visible footer and the
  invisible signed marker

#### Scenario: Unparseable origin degrades to footer-only, never an unbindable marker
- GIVEN the origin remote URL cannot be parsed into `owner/repo`
- WHEN the user explicitly confirms PR creation
- THEN the submitted body ends with the visible footer only, with no
  marker, and PR creation itself proceeds normally

#### Scenario: Reuse-and-append leaves the original marker intact
- GIVEN an open PR already exists for the deploy branch and was created with a valid marker
- WHEN the user pushes additional commits and the confirmed push updates that PR
- THEN `gh pr create` is skipped, the PR body is not rewritten, and the
  original marker remains present and still verifies successfully

#### Scenario: An AI-echoed marker in the accepted description is sanitized away
- GIVEN the user has explicitly accepted an AI-suggested description that
  already contains a deploydeck marker (the model echoed a prior marker
  verbatim)
- WHEN the user explicitly confirms PR creation
- THEN the pre-existing marker is stripped from the submitted body, and the
  body ends with exactly one — genuine — marker, never two

## REMOVED Requirements

None.
