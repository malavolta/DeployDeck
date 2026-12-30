# DeployDeck for VS Code

A VS Code extension that wraps the [`deploydeck`](https://github.com/malavolta/DeployDeck) CLI to provide guided Salesforce commit promotion, prerequisite checks, live progress tracking, and run history right inside the Activity Bar.

## Features

- **CLI Detection & Onboarding**: Automatically detects `deploydeck` on `PATH` (or at the configured `deploydeck.binaryPath`). If missing, displays an onboarding screen with one-click install instructions for macOS, Windows, and Linux plus a **Retry** button.
- **Promote Tab**:
  - Auto-populated from `deploydeck discover --json` (suggested ticket from branch, configured targets/environments, source branch, and candidate commits with merge/already-applied status).
  - **Preview Plan** (`deploydeck plan --json`) showing commits, target org, promotion branch, and warnings without mutating the repository.
  - **Promote** (`deploydeck promote --yes --json --events`) streaming real-time NDJSON phase events from `stderr` and displaying the final structured outcome from `stdout`.
  - **Held-State Resolution** (`deploydeck resume --run ID --action ACTION --json --events`) with action buttons, conflicted file listing, and explicit consent checkboxes for `--confirm-recreate` and `--allow-unvalidated`.
- **Runs Tab**: Displays local run history from `deploydeck runs list --json` with status, phase, hold point, PR link, and a **Resume / Inspect** button for held runs.
- **Doctor Tab**: Displays prerequisite checks from `deploydeck doctor --json` with status indicators and copyable fix commands.

## Configuration

| Setting | Default | Description |
| --- | --- | --- |
| `deploydeck.binaryPath` | `"deploydeck"` | Path to the `deploydeck` CLI executable. |

### Troubleshooting: "DeployDeck CLI not found" / Custom binary path

On macOS and Linux, VS Code launched from the Dock/launcher may not inherit your shell `PATH` (for example, `~/go/bin` or `/opt/homebrew/bin`). If `deploydeck` is already installed but the extension cannot find it, find its full path with `which deploydeck` (macOS/Linux) or `where deploydeck` (Windows), then set `deploydeck.binaryPath`:

1. Open VS Code Settings (`Cmd + ,` on macOS, `Ctrl + ,` on Windows/Linux).
2. Search for `deploydeck.binaryPath`.
3. Set it to the full executable path, for example:
   - macOS (`go install`): `/Users/<user>/go/bin/deploydeck`
   - macOS (Homebrew): `/opt/homebrew/bin/deploydeck`
   - Windows (Scoop): `C:\Users\<user>\scoop\shims\deploydeck.exe`
4. Click **Retry** in the DeployDeck panel.

Or add it directly to your `settings.json`:

```json
{
  "deploydeck.binaryPath": "/Users/<user>/go/bin/deploydeck"
}
```

## Installing `deploydeck`

- **macOS (Homebrew)**: `brew install malavolta/tap/deploydeck`
- **Windows (Scoop)**: `scoop bucket add deploydeck https://github.com/malavolta/scoop-bucket && scoop install deploydeck`
- **Linux (Go)**: `go install github.com/malavolta/DeployDeck/cmd/deploydeck@latest`

## Development

```bash
cd vscode-extension
npm install
npm run compile
```

Press `F5` in VS Code with `vscode-extension/` open to launch an Extension Development Host.
