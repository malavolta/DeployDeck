# Tasks: Jira Status

Strict TDD: every code task is RED (failing test first) then GREEN (minimal code). Source of truth: `odd/tasks/jira-status.md` (S1 to S9). T1 is commit `117950c`; T2 is the command wiring, the renderers and the documentation; T4 is the hardening accepted from the independent verification (S9 extended, S9b); T3 is the independent verification.

## Phase 1: Configuration (S4) — T1

- [x] 1.1 RED: `internal/config/jira_test.go`: the three keys round-trip; an empty entry in either status list; an invalid glob; the keys without `server`; the default pattern; the exact error texts.
- [x] 1.2 GREEN: `internal/config/jira.go`: `ReadyStatuses`, `DoneStatuses`, `ReleaseVersionPattern`, `EffectiveReleaseVersionPattern()`, the three validation rules, `Configured()` extended.

## Phase 2: Issue search and versions (S3) — T1

- [x] 2.1 RED: `internal/jira/search_test.go`: request shape (`jql`, `fields`, `maxResults`), batches of at most 100 keys, `nextPageToken` until `isLast`, a bound on pages, unrequested keys dropped, invalid project key sends nothing, status mapping, malformed bodies, no error leaks the credentials or the query.
- [x] 2.2 GREEN: `internal/jira/search.go`: `Issues`, `Versions`.

## Phase 3: Next release (S5) — T1

- [x] 3.1 RED: `TestPickNextRelease`: released, archived and non-matching versions excluded; `releaseDate` first, then the first `YYYY-MM-DD` in the name; earliest date that is today or later; the dateless fallback; calendar dates in today's location.
- [x] 3.2 GREEN: `PickNextRelease`.

## Phase 4: Renderers (S6, S7, S8, S9) — T2

- [x] 4.1 RED: `cmd/deploydeck/release_jira_test.go`, complete-output equality with hand-built values: the S7 example byte for byte; every header-line variant (`faltan 20 días`, `faltan 1 día`, `es hoy`, no date, no next release, the three `no disponible` texts) and its position after `Rama de release:`; every warning rule and the precedence; rules that need a list that is not configured; a base warning followed by a Jira warning; `falta …` first; `—` for rows without data; `EN MAIN` with `--all`; case-insensitive, trimmed comparison; the S8 example; a detail without fix versions, with several, with a release branch; a Jira warning after a base warning; control characters removed. Fails to compile.
- [x] 4.2 GREEN: `cmd/deploydeck/release_render.go`: `releaseJiraView`, `releaseJiraIssue`, the header line, the `JIRA` column, the warnings, `renderReleaseDetailWith`. The renderers stay pure and `renderReleaseDetail` keeps its signature.

## Phase 5: Command (S1, S2, S3, S9) — T2

- [x] 5.1 RED: command tests on a real temporary repository with a memory store, an injected environment and an `httptest` TLS server recording paths and decoded JQL: the happy path and the request order (`/myself`, search, versions); `--no-jira` (zero requests, zero store reads, the plain board); no credentials; `401`/`403` on identity (no search sent); `500` on search and on identity; a failing versions call; a server that is down; credential-resolution errors; `Deps{}`; `jira.project` or the section missing; an invalid section; another project's ticket; a hostile branch name; `--all`; the detail (one key, no versions request); a hostile server.
- [x] 5.2 RED: the leak assertion (token and base64 of `email:token`) on stdout, stderr and the error of every command test, including a server that echoes the credentials into every field.
- [x] 5.3 GREEN: `cmd/deploydeck/release_jira.go` (`fetchReleaseJira`, `releaseJiraNumber`); `cmd/deploydeck/release.go` (`--no-jira`, the jira-section validation right after loading, the Jira step after the git board, the help text); `cmd/deploydeck/main.go` (`newReleaseCmd(deps)`).
- [x] 5.4 PRESERVE: every pre-existing test of `cmd/deploydeck` passes unchanged; differential check of `release status`, `--all` and the detail between the binary of `117950c` and this change, without Jira and with `--no-jira`: stdout, stderr and exit code identical.

## Phase 6: Documentation — T2

- [x] 6.1 `README.md`: "Jira on the board" (the column, the warning table, the next-release line, the detail, `--no-jira`, Jira is optional and never fails the board), the three keys in the config block and in "Jira".
- [x] 6.2 `docs/HISTORIAS.md`: HU-023 after HU-022, plus its rows in the order list, the estimate table and the e2e index.
- [x] 6.3 `openspec/changes/jira-status/`: proposal, design with the threat matrix, tasks and the `jira-status` spec.

## Phase 7: Verification — T3

- [ ] 7.1 Independent verification of S1 to S9, a real check against `acme.atlassian.net`, and the full suite.

## Phase 8: Hardening (S9, S9b) — T4

- [x] 8.1 RED: `cmd/deploydeck/release_jira_test.go`: format characters (U+202E, U+2066, U+200B, U+FEFF, U+00AD) and U+2028/U+2029 removed in the board and the detail; a status `X  ⚠ Jira la da por cerrada` printed with single spaces, for five kinds of whitespace; a 60-character status cut to 39 plus `…` in the board, whole in the detail, still matching a `readyStatuses` entry given in full, and a look-alike sharing its first 39 characters not matching; the fetch layer alone storing clean values; a token echoed with a removable character in the middle; a stalled identity, search or versions request, and three slow requests that add up, under a shortened deadline.
- [x] 8.2 GREEN: `cmd/deploydeck/release_render.go`: `releaseJiraText` (calls `printable`, then removes Cf and the separators and collapses whitespace), used by the renderer and by the fetch layer; `releaseJiraBoardStatus` (the 40-character cap) for the board cell only; the configured status names cleaned the same way before comparing. `cmd/deploydeck/release_jira.go`: redact, clean, redact again; `releaseJiraDeadline` (30 seconds) as one `context.WithTimeout` over identity, searches and versions.
- [x] 8.3 Regression tests from the verification, green on arrival and each checked by a mutation where the code is in scope: `releaseJiraNumber` boundaries; the fetch layer cleans and redacts on its own (the mutation that had survived); "Jira la da por cerrada" wins on an `EN CURSO` row whose status is in both lists; `internal/jira/search_test.go`: a hostile `nextPageToken` stays one encoded value.
- [x] 8.4 PRESERVE: every pre-existing test passes unedited, including the S7 and S8 samples and the `jira login/status/logout` tests (`printable` is unchanged); differential check of `release status`, `--all` and the detail between the binary of `91c0ecf` and this change: stdout, stderr and exit code identical.
- [x] 8.5 Documentation: `README.md` ("Jira on the board": cleaning, the shortened status, the 30-second limit); this change's spec (the time-limit requirement, the S9 scenarios), design (decisions, threat matrix) and tasks.
