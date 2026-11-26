# Delta for Jira Auth

## ADDED Requirements

### Requirement: Optional Jira Configuration Section

`deploydeck.yaml` SHALL accept an optional `jira` section with `server` and `project`. The token and the e-mail SHALL never be read from this file. The section's rules SHALL apply only when any of its fields is set: `server` SHALL be required and SHALL be an `https` URL with a host and no path (other than empty or `/`), query, fragment or user info; `project`, when set, SHALL match `^[A-Z][A-Z0-9_]+$`. An entirely omitted section SHALL stay valid.

#### Scenario: Omitted section is valid
- GIVEN a `deploydeck.yaml` with no `jira` section
- WHEN the config is loaded and validated
- THEN it is valid, exactly as before this change

#### Scenario: Server is required once the section is present
- GIVEN a `jira` section with only `project` set
- WHEN the config is validated
- THEN it fails with `config: jira.server is required when jira is configured`

#### Scenario: Server must be a bare https URL
- GIVEN `jira.server` set to an `http://` URL, or one with a path, query, fragment or user info
- WHEN the config is validated
- THEN it fails with `config: jira.server %q must be an https URL with a host and no path, query or credentials`

#### Scenario: Project must look like a project key
- GIVEN `jira.project` set to a value that does not match `^[A-Z][A-Z0-9_]+$`
- WHEN the config is validated
- THEN it fails with `config: jira.project %q must look like a Jira project key (for example PROYECTO)`

### Requirement: Token Stored Only In The Operating System's Credential Store

The system SHALL keep the token in the operating system's credential store (macOS Keychain, Windows Credential Manager, Linux Secret Service), one entry per Jira server: service `deploydeck-jira`, account equal to the server host, value the JSON `{"email":"…","token":"…"}`. The token SHALL never be written to `deploydeck.yaml`, `.deploydeck/`, a run artifact, a log, stdout, stderr, an error message or a process argument list.

#### Scenario: Entry shape
- GIVEN a successful login for `https://acme.atlassian.net`
- WHEN the credential store is read
- THEN service `deploydeck-jira`, account `acme.atlassian.net` holds `{"email":"…","token":"…"}`

#### Scenario: No output carries the token
- GIVEN any path of `jira login` or `jira status`, including a credential-store failure and a server that echoes the `Authorization` header
- WHEN the command finishes
- THEN neither stdout, stderr nor the returned error contains the token or the base64 of `email:token`, in plain or JSON-escaped form

### Requirement: Credential Resolution Order

Credentials SHALL be resolved in this order: the environment variables `DEPLOYDECK_JIRA_HOST`, `DEPLOYDECK_JIRA_EMAIL` and `DEPLOYDECK_JIRA_TOKEN`; then the credential-store entry of the configured server; otherwise there are no credentials, which is not an error by itself. The environment credentials SHALL be bound to one server: they SHALL be used only when all three variables are non-empty and `DEPLOYDECK_JIRA_HOST` equals the configured server's host (case-insensitive). None of the three set SHALL continue to the credential store. Some but not all set SHALL be an error. All set with a different host SHALL be an error that names the two hosts and never the e-mail or the token; no request SHALL be sent and the credential store SHALL NOT be used instead. The resolved credentials SHALL carry their source (`environment` or `keyring`). `JIRA_API_TOKEN` SHALL NOT be read.

#### Scenario: Environment wins over the store
- GIVEN the three variables set, `DEPLOYDECK_JIRA_HOST` equal to the configured server's host, and a store entry for the server
- WHEN credentials are resolved
- THEN the environment values are used and the source is `environment`

#### Scenario: Host comparison ignores case and includes the port
- GIVEN the three variables set and `DEPLOYDECK_JIRA_HOST` differing from the configured server's host only in letter case, with the same port when there is one
- WHEN credentials are resolved
- THEN the environment values are used

#### Scenario: Only some variables set
- GIVEN one or two of the three variables set
- WHEN credentials are resolved
- THEN it fails with `jira: set DEPLOYDECK_JIRA_HOST, DEPLOYDECK_JIRA_EMAIL and DEPLOYDECK_JIRA_TOKEN together, or none`
- AND the credential store is not used instead

#### Scenario: Environment credentials are for another host
- GIVEN the three variables set and `DEPLOYDECK_JIRA_HOST` different from the configured server's host
- WHEN credentials are resolved
- THEN it fails with `jira: DEPLOYDECK_JIRA_HOST is %q but jira.server is %q; refusing to send the credentials`
- AND the error contains neither the e-mail nor the token
- AND no request is sent to the configured server

#### Scenario: Stale generic variable is ignored
- GIVEN `JIRA_API_TOKEN` set and nothing else
- WHEN credentials are resolved
- THEN there are no credentials

### Requirement: Identity And Project Checks Against Jira Cloud

The system SHALL talk to Jira Cloud REST API v3 with HTTP Basic auth (e-mail and token) and nothing else. Identity SHALL always be checked with `GET /rest/api/3/myself`: `200` with a non-empty `accountId` is authenticated with the account's display name, a `200` without `accountId` is an error (`jira: malformed response from /rest/api/3/myself`), `401` or `403` is rejected, any other status is an error naming the status. Project visibility SHALL be checked with `GET /rest/api/3/project/<key>`: `200` is visible, `404` is not visible, any other status is an error. The client itself SHALL refuse a key that does not match `^[A-Z][A-Z0-9_]+$` with `jira: invalid project key` and SHALL send no request for it. The client SHALL speak only https, use a 15-second timeout, refuse to follow redirects, read at most 1 MiB of a response and send `Accept: application/json`. No error it returns SHALL contain the token or the `Authorization` header.

#### Scenario: Rejected credentials
- GIVEN credentials Jira does not accept
- WHEN identity is checked
- THEN the result is "rejected" on `401` and on `403`

#### Scenario: A 200 without an account id is not an identity
- GIVEN a server that answers the identity call with `200` and `{}`, `null` or a JSON object without `accountId`
- WHEN identity is checked
- THEN it fails with `jira: malformed response from /rest/api/3/myself`

#### Scenario: Invalid project key sends nothing
- GIVEN a project key such as `.`, `..`, `a/b`, `A?x` or a lower-case key
- WHEN project visibility is checked
- THEN it fails with `jira: invalid project key` and no request is sent

#### Scenario: Redirect is not followed
- GIVEN a server that answers the identity call with a redirect to another host
- WHEN identity is checked
- THEN no request is sent to the other host and the result is an unexpected-status error

#### Scenario: Project not visible
- GIVEN accepted credentials and a project key the account cannot see
- WHEN project visibility is checked
- THEN the result is "not visible"

### Requirement: jira Commands Validate The Jira Section

`jira login`, `jira logout` and `jira status` SHALL validate the `jira` section right after loading the config and before anything else. An invalid section SHALL fail with the validation text prefixed by the command name, SHALL send no request and SHALL save or delete nothing.

#### Scenario: Server with a path
- GIVEN `jira.server` set to an https URL with a path or a query
- WHEN any of the three commands runs
- THEN it fails with `<command>: config: jira.server %q must be an https URL with a host and no path, query or credentials`
- AND nothing is prompted for, requested or stored

#### Scenario: Invalid project key
- GIVEN `jira.project` set to `proyecto` or `..`
- WHEN any of the three commands runs
- THEN it fails with `<command>: config: jira.project %q must look like a Jira project key (for example PROYECTO)`
- AND no request is sent and the credential store is unchanged

### Requirement: jira login Verifies Before Saving

`deploydeck jira login [--email <e>] [--token-stdin]` SHALL require `jira.server`. By default it SHALL ask for the e-mail (unless `--email` is given) and then for the token with terminal echo off. `--token-stdin` SHALL read the token from the first line of standard input, trimmed, with echo off when standard input is a terminal, and SHALL require `--email`. No flag or argument SHALL take the token. It SHALL verify the credentials just entered before saving: identity first, then the project when `jira.project` is set; nothing SHALL be saved or printed to stdout until both pass. On success it SHALL save the entry, replacing a previous one for that server, and print the server, the user's display name, `✔ Autenticado`, `✔ Proyecto <KEY> visible` when `jira.project` is set, and `Token guardado en el almacén de credenciales del sistema.` A credential-store failure SHALL fail the command, print a hint naming the three environment variables on stderr, and never fall back to a file.

#### Scenario: Interactive login succeeds
- GIVEN `jira.server` and `jira.project` configured, a terminal, and a token Jira accepts
- WHEN the user runs `deploydeck jira login` and enters the e-mail and the token
- THEN the entry is saved and stdout shows the server, the user, `✔ Autenticado`, `✔ Proyecto <KEY> visible` and the saved-token line

#### Scenario: Server not configured
- GIVEN no `jira.server`
- WHEN `deploydeck jira login` runs
- THEN it fails with `jira login: jira.server is not configured in deploydeck.yaml`

#### Scenario: --token-stdin requires --email
- GIVEN `--token-stdin` without `--email`
- WHEN the command runs
- THEN it fails with `jira login: --token-stdin requires --email`

#### Scenario: --token-stdin at a terminal reads hidden
- GIVEN `--token-stdin` with `--email` and standard input that is a terminal
- WHEN the command runs
- THEN the token is read with terminal echo off

#### Scenario: Standard input is not a terminal
- GIVEN standard input that is not a terminal and no `--token-stdin`
- WHEN the command runs
- THEN it fails with `jira login: standard input is not a terminal; use --token-stdin`

#### Scenario: Empty e-mail or token
- GIVEN an empty e-mail, or an empty token
- WHEN the command runs
- THEN it fails with `jira login: email is required`, or `jira login: token is required`

#### Scenario: Rejected credentials save nothing
- GIVEN credentials Jira rejects
- WHEN the command runs
- THEN it fails with `jira login: Jira rejected the credentials (check the e-mail and that the token is a classic API token)`
- AND the credential store is unchanged

#### Scenario: A failed login keeps the previous entry
- GIVEN a stored entry for the server and a login that fails (rejected, unexpected status, malformed response, project not visible)
- WHEN the command runs
- THEN the previous entry is byte-identical and stdout is empty

#### Scenario: Project not visible saves nothing
- GIVEN accepted credentials and a configured project the account cannot see
- WHEN the command runs
- THEN it fails with `jira login: authenticated, but project <KEY> is not visible to this account`
- AND the credential store is unchanged

#### Scenario: No project configured
- GIVEN `jira.project` not set
- WHEN login succeeds
- THEN no project request is made and the `✔ Proyecto …` line is omitted

#### Scenario: Credential store fails
- GIVEN accepted credentials and a credential store that cannot save
- WHEN the command runs
- THEN it fails with `jira login: saving the token: <cause>`
- AND stderr shows `Sin almacén de credenciales disponible: usar DEPLOYDECK_JIRA_HOST, DEPLOYDECK_JIRA_EMAIL y DEPLOYDECK_JIRA_TOKEN.`
- AND no file is written

### Requirement: jira logout Deletes The Stored Entry

`deploydeck jira logout` SHALL delete the credential-store entry of the configured server and SHALL exit 0 whether or not there was one. It SHALL require `jira.server`.

#### Scenario: Entry present
- GIVEN a stored entry for the configured server
- WHEN `deploydeck jira logout` runs
- THEN the entry is deleted and stdout shows `Token de Jira eliminado del almacén de credenciales.`

#### Scenario: Entry absent
- GIVEN no stored entry
- WHEN `deploydeck jira logout` runs
- THEN stdout shows `No había token de Jira guardado.` and the exit code is 0

#### Scenario: Server not configured
- GIVEN no `jira.server`
- WHEN `deploydeck jira logout` runs
- THEN it fails with `jira logout: jira.server is not configured in deploydeck.yaml`

### Requirement: jira status Reports Source And Checks

`deploydeck jira status` SHALL be read-only. It SHALL print the server, where the credentials come from (`almacén del sistema (<email>)` or `variables de entorno (<email>)`) and the result of the identity and project checks, and SHALL never print the token. It SHALL exit 1 when there are no credentials, when Jira rejects them, or when the project is not visible. It SHALL require `jira.server`.

#### Scenario: Stored credentials accepted
- GIVEN a stored entry Jira accepts and a visible project
- WHEN `deploydeck jira status` runs
- THEN stdout shows the server, `Credenciales  almacén del sistema (<email>)`, `✔ Autenticado como <name>` and `✔ Proyecto <KEY> visible`

#### Scenario: No credentials
- GIVEN no environment variables and no stored entry
- WHEN `deploydeck jira status` runs
- THEN stdout shows `Credenciales  ninguna — ejecutar: deploydeck jira login`
- AND it exits 1 with `jira status: no credentials`

#### Scenario: Rejected
- GIVEN credentials Jira rejects
- WHEN `deploydeck jira status` runs
- THEN stdout shows `✗ Jira rechaza las credenciales` and it exits 1 with `jira status: credentials rejected`

#### Scenario: Project not visible
- GIVEN accepted credentials and a project the account cannot see
- WHEN `deploydeck jira status` runs
- THEN stdout shows `✗ Proyecto <KEY> no visible` and it exits 1 with `jira status: project not visible`

#### Scenario: Server not configured
- GIVEN no `jira.server`
- WHEN `deploydeck jira status` runs
- THEN it fails with `jira status: jira.server is not configured in deploydeck.yaml`

### Requirement: Doctor Reports Jira Without Blocking

`deploydeck doctor` SHALL include a `Jira` check with the same contract as the AI check: it SHALL never be blocking. It SHALL be skipped (OK) when `jira` is not configured; a warning when there are no credentials, when Jira rejects them, when the project is not visible, when the credentials cannot be resolved (`Jira credentials problem: <error>`), or when Jira cannot be reached; OK otherwise. Its detail SHALL say where the credentials come from (`environment` or `keyring`) and SHALL never include the token.

#### Scenario: Not configured
- GIVEN no `jira` section
- WHEN `deploydeck doctor` runs
- THEN the `Jira` check is OK with `Jira check skipped (jira is not configured)` and the credential store is not read

#### Scenario: No credentials
- GIVEN `jira.server` configured and no credentials
- WHEN `deploydeck doctor` runs
- THEN the `Jira` check is a warning with `no Jira credentials; run: deploydeck jira login`

#### Scenario: Rejected
- GIVEN credentials Jira rejects
- WHEN `deploydeck doctor` runs
- THEN the `Jira` check is a warning with `Jira rejected the credentials (<source>); run: deploydeck jira login`

#### Scenario: Project not visible
- GIVEN accepted credentials and a project the account cannot see
- WHEN `deploydeck doctor` runs
- THEN the `Jira` check is a warning with `authenticated (<source>), but project <KEY> is not visible`

#### Scenario: Credentials cannot be resolved
- GIVEN a half-set environment, environment credentials bound to another host, or an unreadable stored entry
- WHEN `deploydeck doctor` runs
- THEN the `Jira` check is a warning with `Jira credentials problem: <error>`, no request is sent, and doctor's exit code is unaffected

#### Scenario: Jira unreachable
- GIVEN Jira cannot be reached or answers with an unexpected status
- WHEN `deploydeck doctor` runs
- THEN the `Jira` check is a warning with `could not reach Jira: <error>` and doctor's exit code is unaffected

#### Scenario: Accepted
- GIVEN accepted credentials
- WHEN `deploydeck doctor` runs
- THEN the `Jira` check is OK with `authenticated (<source>)`, or `authenticated (<source>), project <KEY> visible` when a project is configured
