# Delta for Jira Status

## ADDED Requirements

### Requirement: Status And Release-Version Configuration Keys

The `jira` section of `deploydeck.yaml` SHALL accept three optional keys: `readyStatuses` (Jira status names that mean "ready to release"), `doneStatuses` (status names that mean "released") and `releaseVersionPattern` (a glob over Jira version names, default `Release *`). Status names SHALL be compared case-insensitively after trimming. No entry of either list SHALL be empty once trimmed, and the pattern SHALL be a valid glob. Setting any of these keys SHALL make the section present, so `server` is then required.

#### Scenario: Empty status entry
- GIVEN `jira.readyStatuses` or `jira.doneStatuses` with an entry that is empty once trimmed
- WHEN the config is validated
- THEN it fails with `config: jira.readyStatuses has an empty entry` or `config: jira.doneStatuses has an empty entry`

#### Scenario: Invalid glob
- GIVEN `jira.releaseVersionPattern` set to `[`
- WHEN the config is validated
- THEN it fails with `config: jira.releaseVersionPattern "[" is not a valid glob`

#### Scenario: Keys without a server
- GIVEN a `jira` section that sets only `readyStatuses`
- WHEN the config is validated
- THEN it fails with `config: jira.server is required when jira is configured`

#### Scenario: Default pattern
- GIVEN no `jira.releaseVersionPattern`
- WHEN the next release is chosen
- THEN the pattern is `Release *`

### Requirement: When Jira Takes Part In The Release Board

`deploydeck release status` SHALL fetch Jira data only when `jira.server` and `jira.project` are configured, `--no-jira` was not given, and credentials resolve (environment variables bound to the host, then the credential store). When `jira` is not configured, `jira.project` is not set, or `--no-jira` is given, the output SHALL be byte-for-byte the output without this change, the credential store SHALL NOT be read and no request SHALL be sent. The command SHALL obtain its Jira collaborators only through `Deps.Jira`.

#### Scenario: Jira not configured
- GIVEN a `deploydeck.yaml` without a `jira` section
- WHEN `release status` runs
- THEN the board has no Jira line and no `JIRA` column, and no request is sent

#### Scenario: Project not set
- GIVEN `jira.server` set and `jira.project` not set
- WHEN `release status` runs
- THEN the board is the one without Jira, the credential store is not read and no request is sent

#### Scenario: --no-jira
- GIVEN Jira configured with valid stored credentials
- WHEN `release status --no-jira` runs
- THEN the board is the one without Jira, the credential store is not read and no request is sent

#### Scenario: No collaborators injected
- GIVEN a command tree built without `Deps.Jira` and Jira configured
- WHEN `release status` runs
- THEN the board is printed with `Jira: no disponible (jira: no dependencies configured)` and exits 0

### Requirement: Jira Never Makes The Board Fail

When Jira is configured but cannot be used, the board SHALL be printed exactly as without Jira plus one header line stating the reason, and the command SHALL exit 0. The reasons SHALL be: no credentials, rejected credentials (`401` or `403`), a credential-resolution error, any request error, and the expiry of the time limit of the Jira step. Any failure at any step SHALL discard the Jira data fetched so far.

#### Scenario: No credentials
- GIVEN Jira configured and neither environment credentials nor a store entry
- WHEN `release status` runs
- THEN the header has `Jira: no disponible (sin credenciales; ejecutar: deploydeck jira login)`
- AND no request is sent and the exit code is 0

#### Scenario: Credentials rejected
- GIVEN credentials Jira answers with `401` or `403` on `/rest/api/3/myself`
- WHEN `release status` runs
- THEN the header has `Jira: no disponible (credenciales rechazadas; ejecutar: deploydeck jira login)`
- AND no search request is sent and the exit code is 0

#### Scenario: Request error
- GIVEN a server that answers the search with `500`
- WHEN `release status` runs
- THEN the header has `Jira: no disponible (jira: unexpected status 500 from /rest/api/3/search/jql)`
- AND the rows are those of the board without Jira and the exit code is 0

#### Scenario: Credential-resolution error
- GIVEN only one or two of `DEPLOYDECK_JIRA_HOST`, `DEPLOYDECK_JIRA_EMAIL` and `DEPLOYDECK_JIRA_TOKEN` set
- WHEN `release status` runs
- THEN the header has `Jira: no disponible (jira: set DEPLOYDECK_JIRA_HOST, DEPLOYDECK_JIRA_EMAIL and DEPLOYDECK_JIRA_TOKEN together, or none)`
- AND no request is sent

### Requirement: Time Limit Of The Jira Step

Everything one run of `release status` asks Jira (the identity check, every search request and the versions) SHALL share a single 30-second deadline, on top of the client's 15 seconds per request. When it expires Jira SHALL be unavailable with the `Jira: no disponible (<error>)` form, the board SHALL be printed without Jira and the command SHALL exit 0.

#### Scenario: A server that does not answer
- GIVEN a server that holds the identity, a search or the versions request past the deadline
- WHEN `release status` runs
- THEN the header has one `Jira: no disponible (…)` line whose reason names the expired deadline
- AND the rows are those of the board without Jira and the exit code is 0

#### Scenario: Slow requests that add up
- GIVEN three requests that each answer inside the deadline but together take longer
- WHEN `release status` runs
- THEN Jira is unavailable: the deadline is one for the run, not one per request

#### Scenario: Deadline in the detail
- GIVEN a server that holds the search past the deadline
- WHEN `release status PROJ-1` runs
- THEN the block is exactly the one without Jira and the exit code is 0

### Requirement: release status Validates The Jira Section

`release status` SHALL validate the `jira` section right after loading the config, with the same rules as the `jira` commands. An invalid section SHALL fail the command with the prefix `release status: `, before any git or network work, with or without `--no-jira`, and SHALL print no board.

#### Scenario: Invalid server
- GIVEN `jira.server` set to `http://jira.example.com`
- WHEN `release status` runs
- THEN it fails with `release status: config: jira.server "http://jira.example.com" must be an https URL with a host and no path, query or credentials`
- AND nothing is written to stdout and the credential store is not read

### Requirement: Requests Sent To Jira

All requests SHALL go through the hardened client (https only, no redirects, 15-second timeout, 1 MiB per response). Identity SHALL be checked first with `GET /rest/api/3/myself`; nothing else SHALL be requested unless it succeeds. Issues SHALL be read with `GET /rest/api/3/search/jql` with `jql=key in (K1, K2, …)`, `fields=summary,status,fixVersions` and `maxResults=100`, in batches of at most 100 keys, each batch following `nextPageToken` until `isLast` is true. Only tickets that match `^<jira.project>-[0-9]+$` exactly SHALL be sent, as keys rebuilt from the validated project key and the number; nothing from a branch name SHALL be concatenated into the JQL. Only the rows the board prints SHALL be asked for. Versions SHALL be read with `GET /rest/api/3/project/<jira.project>/versions`. A key Jira does not return SHALL be "no data"; an issue Jira returns for a key that was not requested SHALL be ignored.

#### Scenario: Request order
- GIVEN Jira configured, valid credentials and a board with stories of the project
- WHEN `release status` runs
- THEN the requests are `/rest/api/3/myself`, then `/rest/api/3/search/jql`, then `/rest/api/3/project/<key>/versions`, in that order

#### Scenario: Ticket of another project
- GIVEN a board with `PROJ-1`, `PROJ-2`, `OTHER-5` and a row without ticket, and `jira.project: PROJ`
- WHEN `release status` runs
- THEN the JQL is exactly `key in (PROJ-1, PROJ-2)`

#### Scenario: Hostile branch name
- GIVEN a merge commit naming the branch `feature/PROJ-1) OR project = SECRET (--UAT`
- WHEN `release status` runs
- THEN the JQL is exactly `key in (PROJ-1)`

#### Scenario: Collapsed EN MAIN section
- GIVEN a board with stories in production and no `--all`
- WHEN `release status` runs
- THEN the keys of the `EN MAIN` stories are not sent
- AND with `--all` they are

#### Scenario: Detail mode
- GIVEN Jira configured and `release status PROJ-1`
- WHEN the command runs
- THEN the JQL is exactly `key in (PROJ-1)` and no versions request is sent

#### Scenario: Detail of another project's ticket
- GIVEN `release status OTHER-5` with `jira.project: PROJ`
- WHEN the command runs
- THEN no request is sent and the block is the one without Jira

### Requirement: Next Release

Among the project's versions that are not released, not archived and whose name matches `releaseVersionPattern`, a version's date SHALL be its `releaseDate` when present, otherwise the first `YYYY-MM-DD` in its name. The next release SHALL be the one with the earliest date that is today or later; when no candidate has a date, the first candidate in Jira's order, without a date. Without a candidate there SHALL be no next release. "Today" SHALL be the date of the command's clock.

#### Scenario: Date taken from the name
- GIVEN an unreleased version `Release 2026-12-16` without `releaseDate` and today 2026-11-26
- WHEN the next release is chosen
- THEN it is `Release 2026-12-16` dated 2026-12-16

#### Scenario: Past versions are skipped
- GIVEN unreleased versions dated 2026-11-20 and 2027-01-20 and today 2026-11-27
- WHEN the next release is chosen
- THEN it is the one dated 2027-01-20

### Requirement: Jira Header Line

When Jira takes part, exactly one line SHALL be inserted right after the `Último fetch:` line, and after `Rama de release:` when that line is present. With data it SHALL be `Jira: <host>` followed, when there is a next release, by ` · próxima release: <name>` and, when the release has a date, ` (<YYYY-MM-DD>, faltan <N> días)`, with `es hoy` for zero days and `faltan 1 día` for one. `<host>` SHALL be the host of `jira.server`. The day count SHALL be the calendar days from today's date to the release date. When Jira is unavailable the line SHALL be `Jira: no disponible (<reason>)`. The line SHALL NOT be printed in the ticket detail.

#### Scenario: Dated release
- GIVEN the next release `Release 2026-12-16` dated 2026-12-16 and today 2026-11-26
- WHEN the board is rendered
- THEN the line is `Jira: acme.atlassian.net · próxima release: Release 2026-12-16 (2026-12-16, faltan 20 días)`

#### Scenario: Release today and tomorrow
- GIVEN a next release dated today, or tomorrow
- WHEN the board is rendered
- THEN the parenthesis is `(<date>, es hoy)`, or `(<date>, faltan 1 día)`

#### Scenario: Release without date
- GIVEN a next release without a date
- WHEN the board is rendered
- THEN the line is `Jira: acme.atlassian.net · próxima release: <name>`

#### Scenario: No next release
- GIVEN no candidate version
- WHEN the board is rendered
- THEN the line is `Jira: acme.atlassian.net`

### Requirement: JIRA Column And Disagreement Warnings

Only when Jira data was fetched, every section of the board SHALL have a `JIRA` column after `MAIN` and before `RAMA`, holding the story's Jira status name or `—` when there is no data (rows without ticket, tickets of other projects, keys Jira did not return, an empty status). Its width SHALL be the longest value of the section or the header word. A disagreement warning SHALL follow any base warning, separated by two spaces; `EN CURSO` rows SHALL keep their `falta …` text first. With R = `readyStatuses` and D = `doneStatuses`, evaluated only for rows with a Jira status, and each rule only when the lists it mentions are configured:

| Row state | Condition on the Jira status | Warning |
|---|---|---|
| `CANDIDATA`, `EN RELEASE` | R configured, status not in R and not in D | `⚠ Jira no la da por lista` |
| `CANDIDATA`, `EN RELEASE`, `EN CURSO` | D configured, status in D | `⚠ Jira la da por cerrada` |
| `EN CURSO` | R configured, status in R | `⚠ Jira la da por lista` |
| `EN MAIN` | D configured, status not in D | `⚠ Jira sin cerrar` |

A row SHALL carry at most one Jira warning; `⚠ Jira la da por cerrada` wins. A warning SHALL never change a row's state, and the summary line SHALL be unchanged.

#### Scenario: Board with Jira data
- GIVEN environments `INT`, `INTEG`, `UAT`, `UAT2`, R = `LISTO PARA LIBERAR`, D = `COMPLETADO`, a candidate without base branch in `EN PROGRESO`, a candidate in `LISTO PARA LIBERAR` and an in-progress story in `LISTO PARA LIBERAR`
- WHEN the board is rendered
- THEN the sections are

```
CANDIDATAS (2)
  HISTORIA       INT  INTEG  UAT  UAT2  MAIN  JIRA                RAMA
  PROYECTO-1996  ✔    ✔      ✔    ✔     ·     EN PROGRESO         feature/PROYECTO-1996-Informe-Demo-Ejemplo  ⚠ sin rama base  ⚠ Jira no la da por lista
  PROYECTO-2371  ✔    ·      ✔    ·     ·     LISTO PARA LIBERAR  refactor/PROYECTO-2371

EN CURSO (1)
  HISTORIA       INT  INTEG  UAT  UAT2  MAIN  JIRA                RAMA
  PROYECTO-2138  ✔    ·      ·    ·     ·     LISTO PARA LIBERAR  UserStory/PROYECTO-2138  falta UAT o UAT2  ⚠ Jira la da por lista
```

#### Scenario: Done wins over not ready
- GIVEN a `CANDIDATA` whose status is in D
- WHEN the board is rendered
- THEN the row ends with `⚠ Jira la da por cerrada`, not `⚠ Jira no la da por lista`

#### Scenario: No lists configured
- GIVEN neither `readyStatuses` nor `doneStatuses`
- WHEN the board is rendered
- THEN the `JIRA` column is shown and no row has a Jira warning

#### Scenario: Comparison ignores case and spaces
- GIVEN D = `COMPLETADO` and a status `completado`
- WHEN the rules are evaluated
- THEN the status is in D

#### Scenario: Jira unavailable
- GIVEN Jira configured and unusable
- WHEN the board is rendered
- THEN there is no `JIRA` column and no Jira warning

### Requirement: Jira In The Ticket Detail

Only when Jira data exists for the ticket, the detail SHALL add ` — <summary>` to its first line, a `JIRA` line after `MAIN` holding the status, then ` · ` and the fix versions joined by `, ` when there are any, and the row's Jira warning as a last line, after any base-warning line. `JIRA` SHALL take part in the label column width. When Jira is unavailable or returned nothing for the ticket, the block SHALL be exactly the one without Jira.

#### Scenario: Detail with Jira data
- GIVEN environments `INT`, `UAT`, a story in production merged into `INT`, status `COMPLETADO`, fix version `Release 2026-11-18` and D = `COMPLETADO`
- WHEN `release status PROYECTO-2320` runs
- THEN the output is

```
PROYECTO-2320 — AREA - Provincia de derivación dinámica para TRAMITE
   INT   MERGEADO  #846  2026-11-11  UserStory/PROYECTO-2320-INT
   UAT   —
   MAIN  MERGEADO
   JIRA  COMPLETADO · Release 2026-11-18
EN MAIN
```

#### Scenario: No fix versions
- GIVEN an issue without fix versions
- WHEN the detail is rendered
- THEN the `JIRA` line holds only the status

#### Scenario: Warning after the base warning
- GIVEN a candidate without base branch whose status is not in R
- WHEN the detail is rendered
- THEN the last two lines are `⚠ sin rama base` and `⚠ Jira no la da por lista`

#### Scenario: Jira unavailable in the detail
- GIVEN Jira configured and unusable
- WHEN `release status PROJ-1` runs
- THEN the block is exactly the one without Jira, with no `Jira:` line, and the exit code is 0

### Requirement: Remote Text And Credential Safety

Nothing read from Jira SHALL be written anywhere but stdout. Every string that comes from Jira (summary, status, fix version names, the version name of the header line) SHALL be cleaned before it is printed, both where it enters the view and again where it is rendered: control characters (Unicode category Cc, which includes ESC, CR, LF and TAB) SHALL be removed; format characters (Unicode category Cf: bidirectional overrides and isolates, zero-width characters, soft hyphen, BOM) and the line and paragraph separators (U+2028, U+2029) SHALL be removed; every run of whitespace SHALL be collapsed to one space and the result trimmed. Every unavailable reason SHALL have its control characters removed. In the board, a status longer than 40 characters SHALL be printed as its first 39 followed by `…`, and the `JIRA` column width SHALL be computed from the shortened value; the disagreement rules SHALL compare the whole cleaned status, and the detail SHALL print status and summary whole. The token and the base64 of `email:token` SHALL never appear in stdout, stderr or an error, also when a server echoes them with a removable character in the middle.

#### Scenario: Summary tries to forge a section
- GIVEN a summary or status `line1\nCANDIDATAS (99)\x1b[2J`
- WHEN the board or the detail is rendered
- THEN it is printed as `line1CANDIDATAS (99)[2J`, the output has no extra line and no ESC byte

#### Scenario: Invisible format characters
- GIVEN a summary or status carrying U+202E, U+2066, U+200B, U+FEFF, U+00AD, U+2028 and U+2029
- WHEN the board or the detail is rendered
- THEN none of them is in the output

#### Scenario: Status imitates a warning
- GIVEN a status `X  ⚠ Jira la da por cerrada` (two spaces, of any kind of whitespace)
- WHEN the board is rendered
- THEN its cell reads `X ⚠ Jira la da por cerrada`, with single spaces only

#### Scenario: Long status
- GIVEN a status of 60 characters that is an entry of `jira.readyStatuses`, written in full
- WHEN the board is rendered
- THEN its cell is the first 39 characters followed by `…`, the column is 40 wide, and the row is treated as ready
- AND the detail prints the 60 characters

#### Scenario: Server splits the echoed token
- GIVEN a server that echoes the token with an ESC, a newline or a zero-width character in the middle
- WHEN `release status` runs
- THEN the output shows `[redacted]` and does not contain the token

#### Scenario: Server echoes the credentials
- GIVEN a server that puts the `Authorization` header and the token into every text field
- WHEN `release status` runs
- THEN the output shows `[redacted]` in their place and contains neither the token nor the base64 of `email:token`

## MODIFIED Requirements

None. Every requirement of `release-board` holds unchanged when Jira does not take part; the additions above apply only when it does.
