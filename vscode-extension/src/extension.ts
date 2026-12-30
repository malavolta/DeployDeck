import * as vscode from 'vscode';
import { DeployDeckCli } from './cli';
import {
  ExtensionState,
  ExtensionToWebviewMessage,
  ProgressEvent,
  PromotionParams,
  ResumeParams,
  WebviewToExtensionMessage,
} from './types';
import { buildWebviewHtml } from './webview/html';

const VIEW_ID = 'deploydeck.panel';

const INSTALL_GUIDE_TEXT = [
  'Install DeployDeck CLI:',
  '• macOS (Homebrew): brew install malavolta/tap/deploydeck',
  '• Windows (Scoop): scoop bucket add deploydeck https://github.com/malavolta/scoop-bucket && scoop install deploydeck',
  '• Linux (Go): go install github.com/malavolta/DeployDeck/cmd/deploydeck@latest',
].join('\n');

function createInitialState(): ExtensionState {
  return {
    phase: 'checking',
    cli: null,
    workspacePath: null,
    showInstallInstructions: false,
    doctor: null,
    doctorError: null,
    doctorLoading: false,
    runs: [],
    runsError: null,
    runsLoading: false,
    discover: null,
    discoverError: null,
    discoverLoading: false,
    planOutcome: null,
    planLoading: false,
    activeOp: null,
    activeOutcome: null,
    events: [],
    generalError: null,
  };
}

class DeployDeckViewProvider implements vscode.WebviewViewProvider {
  private view: vscode.WebviewView | undefined;
  private state: ExtensionState = createInitialState();
  private readonly cli: DeployDeckCli;
  private activeAbort: AbortController | null = null;

  constructor(private readonly extensionUri: vscode.Uri) {
    this.cli = new DeployDeckCli(() =>
      vscode.workspace.getConfiguration('deploydeck').get<string>('binaryPath', 'deploydeck')
    );
  }

  public resolveWebviewView(webviewView: vscode.WebviewView): void {
    this.view = webviewView;
    webviewView.webview.options = {
      enableScripts: true,
      localResourceRoots: [vscode.Uri.joinPath(this.extensionUri, 'media')],
    };
    webviewView.webview.html = buildWebviewHtml(webviewView.webview, this.extensionUri);

    webviewView.webview.onDidReceiveMessage((msg: WebviewToExtensionMessage) => {
      void this.handleMessage(msg);
    });

    webviewView.onDidDispose(() => {
      this.view = undefined;
    });
  }

  public async refreshAll(): Promise<void> {
    if (this.state.phase !== 'ready' || !this.state.workspacePath) {
      await this.bootstrap();
      return;
    }
    await Promise.all([this.loadDoctor(), this.loadRuns(), this.loadDiscover()]);
  }

  public async runDoctorAndShow(): Promise<void> {
    await vscode.commands.executeCommand(`${VIEW_ID}.focus`);
    if (this.state.phase === 'ready' && this.state.workspacePath) {
      await this.loadDoctor();
    } else {
      await this.bootstrap();
    }
  }

  public showInstallInstructions(): void {
    this.state.showInstallInstructions = !this.state.showInstallInstructions;
    this.pushState();
    void vscode.window.showInformationMessage(INSTALL_GUIDE_TEXT, 'Copy macOS', 'Copy Windows', 'Copy Linux').then((pick) => {
      if (pick === 'Copy macOS') {
        void vscode.env.clipboard.writeText('brew install malavolta/tap/deploydeck');
      } else if (pick === 'Copy Windows') {
        void vscode.env.clipboard.writeText(
          'scoop bucket add deploydeck https://github.com/malavolta/scoop-bucket && scoop install deploydeck'
        );
      } else if (pick === 'Copy Linux') {
        void vscode.env.clipboard.writeText('go install github.com/malavolta/DeployDeck/cmd/deploydeck@latest');
      }
    });
  }

  private resolveWorkspacePath(): string | null {
    const folders = vscode.workspace.workspaceFolders;
    if (!folders || folders.length === 0) {
      return null;
    }
    const activeUri = vscode.window.activeTextEditor?.document.uri;
    if (activeUri) {
      const activeFolder = vscode.workspace.getWorkspaceFolder(activeUri);
      if (activeFolder) {
        return activeFolder.uri.fsPath;
      }
    }
    return folders[0].uri.fsPath;
  }

  private post(message: ExtensionToWebviewMessage): void {
    if (!this.view) {
      return;
    }
    void this.view.webview.postMessage(message);
  }

  private pushState(): void {
    this.post({ type: 'state', state: this.state });
  }

  private async handleMessage(msg: WebviewToExtensionMessage): Promise<void> {
    switch (msg.type) {
      case 'ready':
      case 'retryCheck':
        await this.bootstrap();
        break;
      case 'showInstallInstructions':
        this.state.showInstallInstructions = !this.state.showInstallInstructions;
        this.pushState();
        break;
      case 'copyText':
        await vscode.env.clipboard.writeText(msg.text);
        void vscode.window.showInformationMessage('Copied to clipboard.');
        break;
      case 'openUrl':
        if (msg.url.startsWith('https://') || msg.url.startsWith('http://')) {
          await vscode.env.openExternal(vscode.Uri.parse(msg.url));
        }
        break;
      case 'refreshAll':
        await this.refreshAll();
        break;
      case 'runDoctor':
        await this.loadDoctor();
        break;
      case 'loadRuns':
        await this.loadRuns();
        break;
      case 'discover':
        await this.loadDiscover({ ticket: msg.ticket, target: msg.target, source: msg.source });
        break;
      case 'plan':
        await this.runPlan(msg.params);
        break;
      case 'promote':
        await this.runPromote(msg.params);
        break;
      case 'resume':
        await this.runResume(msg.params);
        break;
      case 'cancelActiveOperation':
        if (this.activeAbort) {
          this.activeAbort.abort();
        }
        break;
    }
  }

  private async bootstrap(): Promise<void> {
    const cwd = this.resolveWorkspacePath();
    this.state.phase = 'checking';
    this.state.generalError = null;
    this.state.workspacePath = cwd;
    this.pushState();

    const availability = await this.cli.checkAvailable(cwd ?? undefined);
    this.state.cli = availability;

    if (!availability.available) {
      this.state.phase = 'missing';
      this.pushState();
      return;
    }

    if (!cwd) {
      this.state.phase = 'no-workspace';
      this.pushState();
      return;
    }

    this.state.phase = 'ready';
    this.pushState();

    await Promise.all([this.loadDiscover(), this.loadRuns(), this.loadDoctor()]);
  }

  private async loadDoctor(): Promise<void> {
    const cwd = this.state.workspacePath;
    if (!cwd) {
      return;
    }
    this.state.doctorLoading = true;
    this.state.doctorError = null;
    this.pushState();

    try {
      this.state.doctor = await this.cli.doctor(cwd);
    } catch (err) {
      this.state.doctorError = err instanceof Error ? err.message : String(err);
    } finally {
      this.state.doctorLoading = false;
      this.pushState();
    }
  }

  private async loadRuns(): Promise<void> {
    const cwd = this.state.workspacePath;
    if (!cwd) {
      return;
    }
    this.state.runsLoading = true;
    this.state.runsError = null;
    this.pushState();

    try {
      const result = await this.cli.listRuns(cwd);
      this.state.runs = result.runs;
    } catch (err) {
      this.state.runsError = err instanceof Error ? err.message : String(err);
    } finally {
      this.state.runsLoading = false;
      this.pushState();
    }
  }

  private async loadDiscover(opts: { ticket?: string; target?: string; source?: string } = {}): Promise<void> {
    const cwd = this.state.workspacePath;
    if (!cwd) {
      return;
    }
    this.state.discoverLoading = true;
    this.state.discoverError = null;
    this.pushState();

    try {
      this.state.discover = await this.cli.discover(cwd, opts);
    } catch (err) {
      this.state.discoverError = err instanceof Error ? err.message : String(err);
    } finally {
      this.state.discoverLoading = false;
      this.pushState();
    }
  }

  private async runPlan(params: PromotionParams): Promise<void> {
    const cwd = this.state.workspacePath;
    if (!cwd) {
      return;
    }
    this.state.planLoading = true;
    this.state.activeOutcome = null;
    this.state.generalError = null;
    this.pushState();

    try {
      this.state.planOutcome = await this.cli.plan(cwd, params);
    } catch (err) {
      this.state.planOutcome = {
        status: 'error',
        error: err instanceof Error ? err.message : String(err),
      };
    } finally {
      this.state.planLoading = false;
      this.pushState();
    }
  }

  private async runPromote(params: PromotionParams): Promise<void> {
    const cwd = this.state.workspacePath;
    if (!cwd || this.state.activeOp) {
      return;
    }
    const abort = new AbortController();
    this.activeAbort = abort;
    this.state.activeOp = 'promote';
    this.state.activeOutcome = null;
    this.state.planOutcome = null;
    this.state.events = [];
    this.state.generalError = null;
    this.pushState();

    const onEvent = (event: ProgressEvent) => {
      this.state.events = [...this.state.events, event].slice(-200);
      this.post({ type: 'event', event });
    };

    try {
      const outcome = await this.cli.promote(cwd, params, { onEvent, signal: abort.signal });
      this.state.activeOutcome = outcome;
      if (outcome.status === 'delivered') {
        void vscode.window.showInformationMessage(`DeployDeck: ${outcome.ticket ?? params.ticket} delivered.`);
      } else if (outcome.status === 'held') {
        void vscode.window.showWarningMessage(`DeployDeck: run held (${outcome.holdReason ?? 'action required'}).`);
      } else if (outcome.status === 'delivered_without_pr') {
        void vscode.window.showWarningMessage(`DeployDeck: pushed without PR (gh unavailable).`);
      }
    } catch (err) {
      this.state.activeOutcome = {
        status: 'error',
        error: err instanceof Error ? err.message : String(err),
      };
    } finally {
      this.activeAbort = null;
      this.state.activeOp = null;
      this.pushState();
      void this.loadRuns();
    }
  }

  private async runResume(params: ResumeParams): Promise<void> {
    const cwd = this.state.workspacePath;
    if (!cwd || this.state.activeOp) {
      return;
    }
    const abort = new AbortController();
    this.activeAbort = abort;
    this.state.activeOp = 'resume';
    this.state.events = [];
    this.state.generalError = null;
    this.pushState();

    const onEvent = (event: ProgressEvent) => {
      this.state.events = [...this.state.events, event].slice(-200);
      this.post({ type: 'event', event });
    };

    try {
      const outcome = await this.cli.resume(cwd, params, { onEvent, signal: abort.signal });
      this.state.activeOutcome = outcome;
      if (outcome.status === 'delivered') {
        void vscode.window.showInformationMessage(`DeployDeck: run ${params.runId} delivered.`);
      } else if (outcome.status === 'held') {
        void vscode.window.showWarningMessage(`DeployDeck: run ${params.runId} held (${outcome.holdReason ?? 'action required'}).`);
      }
    } catch (err) {
      this.state.activeOutcome = {
        status: 'error',
        runId: params.runId,
        error: err instanceof Error ? err.message : String(err),
      };
    } finally {
      this.activeAbort = null;
      this.state.activeOp = null;
      this.pushState();
      void this.loadRuns();
    }
  }
}

export function activate(context: vscode.ExtensionContext): void {
  const provider = new DeployDeckViewProvider(context.extensionUri);

  context.subscriptions.push(
    vscode.window.registerWebviewViewProvider(VIEW_ID, provider, {
      webviewOptions: { retainContextWhenHidden: true },
    }),
    vscode.commands.registerCommand('deploydeck.open', async () => {
      await vscode.commands.executeCommand(`${VIEW_ID}.focus`);
    }),
    vscode.commands.registerCommand('deploydeck.refresh', async () => {
      await provider.refreshAll();
    }),
    vscode.commands.registerCommand('deploydeck.doctor', async () => {
      await provider.runDoctorAndShow();
    }),
    vscode.commands.registerCommand('deploydeck.showInstallInstructions', () => {
      provider.showInstallInstructions();
    }),
    vscode.workspace.onDidChangeConfiguration((e) => {
      if (e.affectsConfiguration('deploydeck.binaryPath')) {
        void provider.refreshAll();
      }
    }),
    vscode.workspace.onDidChangeWorkspaceFolders(() => {
      void provider.refreshAll();
    })
  );
}

export function deactivate(): void {
  // Nothing to clean up; active CLI child processes are scoped to the provider.
}
