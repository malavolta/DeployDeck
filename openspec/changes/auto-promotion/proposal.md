# Proposal: Auto Promotion

## Intent

Promoting a ticket to an environment takes 12 key actions to reach the pull request. Four are decisions (menu, ticket, commits, target). The other eight only confirm what the screen already shows: the plan, the pick verification, the package, the queue, the push (twice) and the PR (twice). The user asked for the flow to run on its own once the target is chosen, stop only where something needs a person (a conflict, for example), and hand back the final result: the PR.

This change makes that the default. After the plan is confirmed, DeployDeck runs every later step by itself, stops on a real blocker and ends on the created PR. `deploydeck.yaml` can turn it off, globally or per target.

**Delivery phase:** Fase 5 Productizacion. Implements HU-024.

## Scope

### In Scope
- An optional `automation` section in `deploydeck.yaml`: `mode` (`auto` | `manual`), `prTitle` (`formula` | `ai`), `stops` (checkpoints that always wait) and `environments` (a per-target `mode` override, keyed by branch or glob).
- A pilot inside the TUI that confirms the pure-confirmation screens of the promotion flow: pick verification, package review, queue review, the success screen, the push confirmation and the PR creation.
- Holds: the pilot stops, and says why, on a partial promotion, an unclean pick, an empty, sensitive or destructive package, a failed queue query, a validation that did not end in `Succeeded`, a failed push and a failed PR creation.
- The plan preview stays a stop. In automatic mode it states that confirming also pushes the branch and creates the PR: that confirmation is the consent for both.
- Pause and re-engage: any back or edit key pauses the pilot; the advance key of the screen it paused on re-engages it.
- PR title policy: the formula title, or the local model's suggestion with the formula title as fallback.
- Resume: the run record stores that the run was automatic and a resumed run honors it.
- A progress timeline above the screen while an automatic run goes from branch creation to the PR, and an explicit "delivered without a PR" line when `gh` cannot create it.
- Docs: README and HU-024 in `docs/HISTORIAS.md`.

### Out of Scope
- Quick deploy: still behind the gate and the typed `DESPLEGAR`.
- Re-promotion and the standalone delta and validation modes: they keep their step-by-step flow.
- Resolving a cherry-pick conflict or a branch collision on the user's behalf.
- Retrying a failed step automatically.
- Merging the PR, or any step after it.

## Capabilities

### New Capabilities
- `auto-promotion`: the `automation` configuration, the pilot, its checkpoints and holds, pause and re-engage, the PR title policy, resume and the progress view.

### Modified Capabilities
- `push-pr-preparation`: the explicit push and PR confirmations apply to manual mode; in automatic mode the plan confirmation covers both. A run without an authenticated `gh` is shown as delivered without a PR.
- `deploy-queue`: the queue review waits for the user in manual mode; in automatic mode it stops only on a failed query or a configured stop.
- `ai-pr-summary`: states the behavior that is implemented. In manual mode the suggestion is requested proactively and never accepted without the explicit key; in automatic mode the title policy decides.
- `tui-presentation`: the pause line, the plan preview's consent line and the progress timeline.

## Approach

Every confirmation key of the flow already ran a block of code in its key handler. Those blocks became methods (`internal/app/advance.go`) that the key handler calls. The pilot (`internal/app/autopilot.go`) is a table of checkpoints: for each one, the state it applies to, the condition that holds it and the same advance method the key runs. `Model.Update` calls one settle step after every message; while the pilot is engaged and the model sits on a checkpoint that nothing holds, settle runs its advance action. The automatic flow therefore cannot take a path the manual flow does not have, and no key handler knows about automatic mode.

The progress view is a pure function of the model (`internal/app/progress.go`).

## Affected Areas

| Area | Impact | Description |
|------|--------|-------------|
| `internal/config/automation.go`, `config.go`, `load.go`, `validate.go` | New / Modified | `automation` section, `AutomationFor`, defaults in `Load`, validation |
| `internal/app/advance.go`, `keys.go` | New / Modified | Advance actions extracted from the key handlers |
| `internal/app/autopilot.go`, `app.go`, `update.go` | New / Modified | Pilot, checkpoint table, settle hook, title policy in `onPrepDone`, resume |
| `internal/app/progress.go`, `view.go` | New / Modified | Step list, timeline, pause line, consent line, delivered-without-PR line |
| `internal/runs/writer.go` | Modified | `Record.Auto` (`json:"auto,omitempty"`) |
| `README.md`, `docs/HISTORIAS.md` | Modified | Documentation |

## Risks

| Risk | Likelihood | Mitigation |
|------|------------|------------|
| A push and a PR now happen with no key pressed on their own screens | High (by design) | The plan preview is always a stop and states it. `stops: [push]` or `[pr]` restores a stop; `mode: manual` restores every confirmation. |
| An unvalidated branch is pushed | Low | The pilot pushes only after this run's own validation ended in `Succeeded`. A partial success and a reused branch with nothing new both hold. |
| Existing users get automatic mode without asking for it | High (by design) | It is the requested default. The plan preview says what will happen before anything runs. |
| A failing step loops | Low | A failed push or PR holds and is never retried; an advance that does not move the flow pauses the pilot; the settle loop is bounded. |
| Automatic mode reaches production | Med | Automation ends at the PR. The deploy stays behind the gate and the typed `DESPLEGAR`. `environments` can set production targets to `manual`. |

## Rollback Plan

Set `automation.mode: manual` to get the previous flow without a new build. To remove the feature, revert the branch: the only persisted change is the optional `auto` field of `run.json`, which older builds ignore.

## Dependencies

- None new. `gh` remains optional: without it the run ends on the pushed branch and the compare URL.
- `automation.prTitle: ai` requires the existing `ai` section to be enabled.

## Success Criteria

- [x] With the default configuration, confirming the plan of a clean promotion ends on the PR URL with no further key.
- [x] Every hold stops the run on the existing screen with `automático en pausa: <motivo>`.
- [x] With `mode: manual`, or a configuration built without `Load`, every existing test passes unmodified and every view is byte-identical.
- [x] No push happens without a `Succeeded` validation in the same run.
- [ ] Manual check against a real repository and sandbox.
