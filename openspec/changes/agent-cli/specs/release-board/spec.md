# Delta for Release Board

`deploydeck release status` gains `--json` (HU-025). The capability is defined by the pending change `release-board`, extended by `jira-status`; nothing in them changes. The text output is byte-identical without the flag.

## ADDED Requirements

### Requirement: JSON Output

With `--json`, `deploydeck release status` SHALL print, instead of the board or the detail, one JSON document on standard output with the same information, and SHALL keep its exit status. A failure SHALL be `{"error": "release status: <message>"}` on standard output, with nothing on standard error and exit status 1.

The board document SHALL carry:

| Field | Content |
|---|---|
| `window` | `start`; `source`: `--since` or `release.window` (with `value` as written), `previous-release` (with `value` the release branch) or `default` |
| `lastFetch` | the repository's fetch time; absent when unknown |
| `releaseBranch` | present with `--release` |
| `environments` | the environment branches, in column order |
| `jira` | absent when Jira takes no part; else `available`, and `unavailable` (the reason), or `host` and `nextRelease` (`name`, `date` as `YYYY-MM-DD`, `daysLeft`; `date` and `daysLeft` absent for a release without a date, `daysLeft` also for a past date) |
| `stories` | the rows the board prints, section by section; the stories in production only with `--all` |
| `summary` | `candidates`, `inProgress`, `inRelease`, `noTicket`, `inProduction`; it counts every story, listed or not |

Each story SHALL carry `key`, `ticket`, `state` (`candidate`, `in_progress`, `in_release`, `no_ticket` or `in_production`), `branch`, `merged` (environment to boolean), `inRelease` (only with a release branch), `inProduction`, `missing` (the environments an in-progress story lacks), `base` (`status`: `matches`, `differs`, `missing` or `unknown`; `unmatched`; `total`) when the base was checked, `note` (the row's annotation, as printed) and `jira` (`status`, `warning`) when Jira has the issue.

With a `TICKET` argument the document SHALL be `releaseBranch`, `environments` and `story`: the row above plus `merges` (every merge inside the window: `environment`, `branch`, `pr`, `date`, `sha`) and, under `jira`, `summary` and `fixVersions`.

#### Scenario: Board as JSON
- GIVEN 2 candidates and 39 stories in production
- WHEN `deploydeck release status --json` runs
- THEN `summary.candidates` is 2, `summary.inProduction` is 39 and `stories` holds no story in production

#### Scenario: Failure as JSON
- GIVEN no `branches.production`
- WHEN `deploydeck release status --json` runs
- THEN standard output is `{"error": "release status: branches.production is not configured"}` and the exit status is 1

#### Scenario: Without the flag nothing changes
- GIVEN any repository
- WHEN `deploydeck release status` runs without `--json`
- THEN the output is the one `release-board` and `jira-status` specify

## MODIFIED Requirements

None.

## REMOVED Requirements

None.
