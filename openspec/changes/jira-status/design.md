# Design: Jira Status

## Technical Approach

`release status` computes the git board exactly as before. Then, only when `jira.server` and `jira.project` are set and `--no-jira` was not given, `fetchReleaseJira` resolves the credentials, checks identity, asks for the issues of the rows the board prints and for the project's versions, and returns a `releaseJiraView` of plain values. The renderers receive that view next to the board. A zero view means Jira did not take part and the output is the one of HU-021; a view with only a reason adds one header line. Jira is read through the HU-022 client and `Deps.Jira`, so no test reaches the real keychain or network.

## Verified Facts

| Fact | Evidence |
|---|---|
| Jira answers a search made with rejected credentials with `200` and zero issues | `odd/tasks/jira-status.md` S3; reason identity is checked first |
| Real versions carry the date only in their name (`Release 2026-12-16` has no `releaseDate`) | `odd/tasks/jira-status.md` S5 |
| A git ref cannot contain a space, but the board reads branch names from merge subjects, and `Merge branch '<name>' into <x>` accepts any text without a quote | `internal/release/subject.go`; `TestRunReleaseStatus_Jira_HostileBranchNameCannotAlterTheJQL` |
| `config.Load` does not validate | `loadJiraConfig` in `cmd/deploydeck/jira.go`; hence the explicit `cfg.Jira.Validate()` |
| `httptest` TLS server URLs pass the `jira.server` validation, and the header shows the host with its port | `TestRunReleaseStatus_Jira_HappyPath` |
| The S8 example's label column is five wide although its longest label has four letters | It is the real four-environment output with the `INTEG` and `UAT2` lines left out; `TestRenderReleaseDetail_JiraSpecSample` pins both shapes |

## Architecture Decisions

| Decision | Options | Tradeoff | Choice |
|---|---|---|---|
| When Jira takes part | Whenever `jira.server` is set; only with `jira.project` too | Without a project there is no key to rebuild and no versions to ask for | **`jira.server` and `jira.project`**, and not `--no-jira` |
| A Jira failure | Fail the command; warn and continue | The board worked without Jira yesterday; an outage must not take it away | **One header line** `Jira: no disponible (<reason>)`, exit 0, the board as without Jira |
| An invalid `jira:` section | Treat as unavailable; fail | It is a configuration error and would otherwise be silently ignored | **Fail** with `release status: config: jira.…`, before any git or network work, also with `--no-jira` |
| Order of the requests | Search directly; identity first | A search with rejected credentials is a `200` with no issues: every row would read "no data" | **`/myself` first**; nothing else runs unless it succeeds |
| Which keys are sent | The row's ticket as is; a rebuilt key | The ticket comes from a branch name through a user-written regex | **Rebuilt**: the ticket must match `^<project>-[0-9]+$`; only the integer travels, and the client builds `<project>-<n>` |
| Which rows are asked for | Every story of the window; the rows that are printed | The collapsed `EN MAIN` section prints no row, and asking for its keys sends data nobody reads | **Printed rows**: `EN MAIN` rows only with `--all`; in the detail, only the requested ticket and no versions |
| Partial success | Keep the issues when versions fail; all or nothing | A half-Jira board has two shapes to explain | **All or nothing**: any failure discards what was fetched |
| How the renderer gets Jira data | A client; plain values | A client in the renderer makes it impure and untestable by equality | **Plain values** in `releaseBoardView.Jira`; the zero value is "no Jira" |
| Where remote text is cleaned | In the command; in the renderer | Either alone leaves a path where a hand-built view prints raw text | **Both**, with one helper (`releaseJiraText`): the command cleans and redacts the credentials when it fills the view; the renderer cleans again at print time |
| What cleaning removes | Control characters only; also format characters and extra whitespace | A bidirectional override reorders what the terminal shows, and two spaces inside a status look like the gap before a warning | **Cc, Cf, U+2028 and U+2029 removed; runs of whitespace collapsed to one space; trimmed**. `printable`, which the `jira` commands use, is unchanged |
| Redaction and cleaning order | Redact then clean; clean then redact | Cleaning first un-splits a token a server broke with a removable character, but collapsing whitespace could alter a secret that has spaces | **Redact, clean, redact again** |
| A very long status | Print it whole; cut it | One long status widens the column of its whole section | **Board: 39 characters plus `…` past 40**, width from the cut value; the rules compare the whole status and the detail prints it whole |
| Status lists against a collapsed status | Trim the configured names; clean them like the status | A configured name with two spaces would stop matching once the status is collapsed | **The configured names go through the same cleaning** before the case-insensitive comparison |
| Total time of the Jira step | The client's 15 seconds per request only; one deadline for the run | A batch of slow requests could hold the board for minutes | **One 30-second deadline** (`releaseJiraDeadline`) over identity, searches and versions; expiry is an unavailable reason |
| How the command gets collaborators | `secret.NewKeyring()` in the command; `Deps.Jira` | A built-in keyring lets a test reach the real keychain | **`Deps.Jira`**; `nil` is `Jira: no disponible (jira: no dependencies configured)` |
| Day count | Duration between instants; calendar days | A daylight-saving change between the two dates shifts a duration by an hour | **Calendar days** between the two dates |
| A status that is empty once cleaned | Print an empty cell; treat as no status | An empty cell breaks the column and an empty status matches no list | **`—`** and no warning |

## Data Flow

```
release status [TICKET] [--no-jira]
  resolveRoots -> cfg
  cfg.Jira.Validate()                      (invalid -> "release status: config: jira.…", nothing printed)
  git board: Collect -> Classify -> CompareBases        (unchanged)

  Jira takes part?  jira.server && jira.project && !--no-jira
    no  -> render as HU-021
    yes -> fetchReleaseJira(rows that are printed)
             Deps.Jira == nil                 -> no disponible (jira: no dependencies configured)
             jira.Resolve(host, getenv, store)  error -> no disponible (<error>)
                                                none  -> no disponible (sin credenciales; …)
             jira.NewClient
             Myself                           401/403 -> no disponible (credenciales rechazadas; …)
             Issues(project, numbers)         only ^<project>-[0-9]+$ tickets, as integers
             Versions(project)                board only
             PickNextRelease(versions, pattern, now)
             all requests under one 30-second deadline    expired -> no disponible (<error>)
             every remote string: redacted, cleaned (releaseJiraText), redacted again
             every error: control characters removed, then redacted

  board : header line + JIRA column + warnings      (unavailable: header line only)
  detail: summary, JIRA line, warning               (unavailable or no data: the HU-021 block)
```

## File Changes

| File | Action | Description |
|---|---|---|
| `internal/config/jira.go` | Modify | The three keys, their validation, `EffectiveReleaseVersionPattern()` (T1) |
| `internal/jira/search.go` | Create | `Issues`, `Versions`, `PickNextRelease` (T1) |
| `cmd/deploydeck/release_jira.go` | Create | `fetchReleaseJira`, `releaseJiraNumber` |
| `cmd/deploydeck/release.go` | Modify | `newReleaseCmd(deps)`, `--no-jira`, `releaseStatusArgs.NoJira` and `.Jira`, the validation, the Jira step, `releasePrintedStories` |
| `cmd/deploydeck/release_render.go` | Modify | `releaseJiraView`, `releaseJiraIssue`, header line, `JIRA` column, warnings, `renderReleaseDetailWith` |
| `cmd/deploydeck/main.go` | Modify | Passes `deps` to `newReleaseCmd` |
| `cmd/deploydeck/release_jira_test.go` | Create | Renderer and command tests |
| `README.md`, `docs/HISTORIAS.md` | Modify | Documentation; HU-023 and its index rows |

Boundaries: `internal/jira` stays the only package that sends a request to Jira and the only one that builds a JQL. `release_render.go` imports neither `internal/jira` nor `net/http`. `secret.NewKeyring()` is still called only from production wiring.

## Testing Strategy (Strict TDD)

| Layer | What | Approach |
|---|---|---|
| Unit | Config keys | Table cases for each rule and the exact error texts (T1) |
| Unit | `Issues`, `Versions`, `PickNextRelease` | `httptest` TLS server; batching, pagination, statuses, malformed bodies, token-free errors (T1) |
| Renderer | Board and detail with Jira | Hand-built views; equality of the complete output, including the S7 example byte for byte |
| Command | `runReleaseStatus` with Jira | A real temporary repository, a memory store, an injected environment, a fake Jira recording paths and decoded JQL, a fixed clock; complete output |
| Command | The cobra tree | `Deps.Jira` injected; the flag; `Deps{}` proves there is no keychain fallback |
| Leak | Every command test | One assertion on stdout, stderr and the error for the token and the base64 of `email:token`, including a server that echoes the credentials into every field |
| Preserve | The board without Jira | Every pre-existing test unchanged; differential check against the binary of `117950c` |

## Threat Matrix

| Threat | Mitigation | Evidence |
|---|---|---|
| JQL injection through a ticket that is almost a key (`PROJ-0`, `PROJ--1`, `PROJ-١٢`, `PROJ-1\n`, `PROJ-5&maxResults=9`, an overflowing number) | `releaseJiraNumber` accepts only `<project>-` followed by ASCII digits that make a positive `int` | `TestReleaseJiraNumber_Boundaries` |
| JQL injection through a branch name (`feature/PROJ-1) OR project = SECRET (--UAT`) | A row's ticket is used only when it matches `^<jira.project>-[0-9]+$` exactly; the digits are parsed to an integer and the client rebuilds `<project>-<n>` from the validated project key. Nothing from a branch name is concatenated into the JQL. A loose `ticketPatterns` entry that lets junk into the ticket yields a row without Jira data and no search at all | `TestRunReleaseStatus_Jira_HostileBranchNameCannotAlterTheJQL` (decoded JQL is exactly `key in (PROJ-1)`), `TestRunReleaseStatus_Jira_OnlyTheProjectsKeysAreSent`, `TestIssues_InvalidProjectKeySendsNothing` |
| JQL injection through `jira.project` | The section is validated before anything else (`^[A-Z][A-Z0-9_]+$`); the client checks the shape again | `TestRunReleaseStatus_Jira_InvalidSection_FailsBeforeAnything` |
| Terminal escape or forged board lines through Jira text (summary, status, fix version and version names) | Control characters (Unicode category Cc: ESC, CR, LF, TAB and the rest) are removed from every Jira string in the command and again in the renderer; the unavailable reason loses its control characters too | `TestRenderReleaseBoard_JiraControlCharactersRemoved`, `TestRenderReleaseDetail_JiraControlCharactersRemoved`, `TestRenderReleaseBoard_JiraUnavailableReasonIsOneLine`, `TestRunReleaseStatus_Jira_HostileServer`, `TestFetchReleaseJira_CleansAndRedactsOnItsOwn` (the fetch layer alone) |
| Reordered or hidden text through format characters (bidirectional overrides and isolates, zero-width characters, soft hyphen, BOM, line and paragraph separators) | Unicode category Cf, U+2028 and U+2029 are removed from every Jira string, in the command and again in the renderer | `TestRenderRelease_JiraFormatCharactersRemoved`, `TestFetchReleaseJira_FullCleaning`, `TestRunReleaseStatus_Jira_HiddenCharactersAndLongStatus` |
| A status that imitates a warning (`X  ⚠ Jira la da por cerrada`) or the gap between cells | Every run of whitespace (`unicode.IsSpace`: spaces, no-break and ideographic spaces included) becomes one space, after the removals, so no Jira string holds two spaces in a row | `TestRenderRelease_JiraWhitespaceCollapsed` |
| A very long status pushes the branch and the warnings off the screen | In the board a status longer than 40 characters is cut to 39 plus `…` and the column is sized from the cut value; the rules still compare the whole status, so a status that only shares its first 39 characters with a configured one does not match | `TestRenderRelease_JiraLongStatus` |
| A slow or stalling server holds the board (many requests, each inside the client's 15 seconds) | One 30-second deadline covers the identity check, every search request and the versions; when it expires Jira is unavailable and the board is printed without it, exit 0 | `TestRunReleaseStatus_Jira_Deadline`, `TestReleaseJiraDeadline_IsThirtySeconds` |
| A hostile `nextPageToken` rewrites the follow-up search (`x&jql=project=SECRET&maxResults=9999#f`) | The token is one URL-encoded query value: the follow-up request has exactly one `jql`, the original, and `maxResults=100` | `TestIssues_HostileNextPageTokenIsEncoded` |
| A false "authenticated" from a `200` search (Jira answers rejected credentials with `200` and no issues) | `GET /rest/api/3/myself` runs first; `401`/`403` is `credenciales rechazadas` and no search is sent. A `200` without an issues array is malformed, never "zero issues" | `TestRunReleaseStatus_Jira_Rejected_NeverSearches`, `TestIssues_MalformedBody` |
| The credential in an error or in the output | Client errors name the path only. Every error goes through the HU-022 redactor (token and base64 of `email:token`, plain and JSON-escaped) after its control characters are removed. Every remote string is redacted as it came, cleaned, and redacted again, so neither a token split with a removable character (ESC, newline, zero-width, bidirectional override) nor one whose whitespace the cleaning would collapse gets through. A resolution error is redacted against the environment's credentials | `assertNoLeak` on every command test; `TestRunReleaseStatus_Jira_HostileServer`; `TestFetchReleaseJira_SplitTokenIsRedacted`; `TestFetchReleaseJira_TokenWithSpacesIsNotLeakedCollapsed`; `TestSearch_NoErrorLeaksTheCredentials` |
| A Jira outage breaks the board | Every failure (no credentials, rejection, resolution error, transport error, unexpected status, malformed body) becomes one header line; the rows are those of the board without Jira and the exit code is 0. The client's 15-second timeout bounds each request | `TestRunReleaseStatus_Jira_RequestFailures`, `TestRunReleaseStatus_Jira_NoCredentials`, `TestRunReleaseStatus_Jira_CredentialResolutionErrors` |
| A server returns keys that were not requested, to add or overwrite rows | The client keeps only issues whose key was asked for and the first answer per key; the command only looks up the keys of its own rows, so Jira can never add a row | `TestIssues_UnrequestedKeysAreDropped`; `fetchReleaseJira` |
| A test or an unwired command tree reaches the real keychain or network | Collaborators come only from `Deps.Jira`; `nil` is a fixed unavailable reason | `TestReleaseStatusCmd_Jira_NoInjectedDeps_NeverReachesTheKeychain` |
| The credential store is read when Jira does not take part | `--no-jira`, a missing `jira.project` or a missing section returns before `fetchReleaseJira` | `TestRunReleaseStatus_NoJiraFlag_NeverReadsTheStore`, `TestRunReleaseStatus_Jira_NotConfigured_SendsNothing` |
| Ambient credentials sent to a host a cloned repository chose | Unchanged from HU-022: environment credentials are bound to `DEPLOYDECK_JIRA_HOST`; a mismatch is an unavailable reason and no request | `TestRunReleaseStatus_Jira_CredentialResolutionErrors` |
| A never-ending or huge search | At most 50 pages per batch; 1 MiB per response | `TestIssues_StopsAfter50PagesOfANeverEndingSearch`, `TestIssues_OversizedBodyIsTruncatedNotBuffered` |
| Jira data written to disk | Nothing read from Jira is written anywhere but stdout; the command creates no file | `TestRunReleaseStatus_Jira_NothingButStdout`, `TestRunReleaseStatus_Jira_HappyPath` (repository state unchanged) |

## Migration / Rollout

No migration is required. A config without `jira.project` produces the same board as before, byte for byte. A repository that already has `jira.server` and `jira.project` (set for `jira login`) starts showing Jira on the board as soon as credentials resolve; `--no-jira` restores the previous output.

## Open Questions

- The S8 example in `odd/tasks/jira-status.md` cannot be produced by any board: its label column is five wide with four-letter labels. This change keeps HU-021's rule (the column is as wide as the longest printed label). To be confirmed with the spec's author.
- Resolved in T4: Unicode format characters (bidirectional overrides and the rest of category Cf) and the line and paragraph separators are now removed too, and whitespace is collapsed.
- Widths count characters, so wide (CJK) text in a status misaligns its section; recorded by the verification, not changed.
- A collapsed `EN MAIN` section is not asked for. If a later change wants a count of "in production but not closed in Jira" without `--all`, those keys will have to be requested.
