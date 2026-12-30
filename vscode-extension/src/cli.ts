import { spawn } from 'child_process';
import {
  CliAvailability,
  DiscoverResult,
  DoctorResult,
  JsonError,
  Outcome,
  ProgressEvent,
  PromotionParams,
  ResumeParams,
  RunsListResult,
} from './types';

export interface RunCommandOptions {
  cwd?: string;
  onEvent?: (event: ProgressEvent) => void;
  signal?: AbortSignal;
}

export interface RawCommandResult {
  exitCode: number | null;
  stdout: string;
  stderr: string;
}

function isJsonError(value: unknown): value is JsonError {
  return (
    typeof value === 'object' &&
    value !== null &&
    'error' in value &&
    typeof (value as JsonError).error === 'string'
  );
}

function parseJson<T>(raw: string): T | null {
  const trimmed = raw.trim();
  if (!trimmed) {
    return null;
  }
  try {
    return JSON.parse(trimmed) as T;
  } catch {
    return null;
  }
}

function parseEventLine(line: string): ProgressEvent | null {
  const trimmed = line.trim();
  if (!trimmed) {
    return null;
  }
  try {
    const parsed = JSON.parse(trimmed) as Record<string, unknown>;
    if (
      parsed &&
      typeof parsed === 'object' &&
      parsed.type === 'phase' &&
      typeof parsed.phase === 'string' &&
      typeof parsed.status === 'string'
    ) {
      return parsed as unknown as ProgressEvent;
    }
  } catch {
    // Ignore non-JSON stderr lines (e.g. unexpected warnings) so streaming continues.
  }
  return null;
}

/**
 * Wrapper around the `deploydeck` CLI binary.
 */
export class DeployDeckCli {
  constructor(private readonly getBinary: () => string) {}

  get binary(): string {
    const configured = this.getBinary().trim();
    return configured.length > 0 ? configured : 'deploydeck';
  }

  /**
   * Checks whether the `deploydeck` binary is executable in PATH (or at the configured path).
   */
  async checkAvailable(cwd?: string): Promise<CliAvailability> {
    const bin = this.binary;
    try {
      const res = await this.exec(bin, ['--version'], { cwd });
      if (res.exitCode === 0) {
        const version = res.stdout.trim() || res.stderr.trim();
        return { available: true, binary: bin, version };
      }
      return {
        available: false,
        binary: bin,
        error: (res.stderr || res.stdout || `Exited with code ${res.exitCode}`).trim(),
      };
    } catch (err) {
      const message = err instanceof Error ? err.message : String(err);
      return { available: false, binary: bin, error: message };
    }
  }

  /**
   * Runs `deploydeck doctor --json`.
   * Exit code 1 can mean either blocking checks (valid DoctorResult) or a fatal error ({ error }).
   */
  async doctor(cwd: string): Promise<DoctorResult> {
    const res = await this.exec(this.binary, ['doctor', '--json'], { cwd });
    const parsed = parseJson<DoctorResult | JsonError>(res.stdout);
    if (parsed && 'checks' in parsed && Array.isArray(parsed.checks)) {
      return parsed;
    }
    if (parsed && isJsonError(parsed)) {
      throw new Error(parsed.error);
    }
    throw new Error(this.formatUnexpectedError('doctor', res));
  }

  /**
   * Runs `deploydeck runs list --json`.
   */
  async listRuns(cwd: string): Promise<RunsListResult> {
    const res = await this.exec(this.binary, ['runs', 'list', '--json'], { cwd });
    const parsed = parseJson<RunsListResult | JsonError>(res.stdout);
    if (parsed && 'runs' in parsed && Array.isArray(parsed.runs)) {
      return parsed;
    }
    if (parsed && isJsonError(parsed)) {
      throw new Error(parsed.error);
    }
    throw new Error(this.formatUnexpectedError('runs list', res));
  }

  /**
   * Runs `deploydeck discover --json` with optional ticket/target/source overrides.
   */
  async discover(
    cwd: string,
    opts: { ticket?: string; target?: string; source?: string } = {}
  ): Promise<DiscoverResult> {
    const args = ['discover', '--json'];
    if (opts.ticket?.trim()) {
      args.push('--ticket', opts.ticket.trim());
    }
    if (opts.target?.trim()) {
      args.push('--target', opts.target.trim());
    }
    if (opts.source?.trim()) {
      args.push('--source', opts.source.trim());
    }

    const res = await this.exec(this.binary, args, { cwd });
    const parsed = parseJson<DiscoverResult | JsonError>(res.stdout);
    if (parsed && isJsonError(parsed)) {
      throw new Error(parsed.error);
    }
    if (parsed && 'targets' in parsed && Array.isArray(parsed.targets)) {
      return parsed;
    }
    throw new Error(this.formatUnexpectedError('discover', res));
  }

  /**
   * Runs `deploydeck plan --ticket ... --target ... --json`.
   */
  async plan(cwd: string, params: PromotionParams): Promise<Outcome> {
    const args = ['plan', '--ticket', params.ticket.trim(), '--target', params.target.trim()];
    if (params.source?.trim()) {
      args.push('--source', params.source.trim());
    }
    if (params.commits && params.commits.length > 0) {
      args.push('--commits', params.commits.join(','));
    }
    args.push('--json');

    const res = await this.exec(this.binary, args, { cwd });
    return this.parseOutcome('plan', res);
  }

  /**
   * Runs `deploydeck promote --ticket ... --target ... --yes --json --events`.
   * Streams NDJSON phase events from stderr via `onEvent` and returns the final stdout Outcome.
   */
  async promote(
    cwd: string,
    params: PromotionParams,
    options: { onEvent?: (event: ProgressEvent) => void; signal?: AbortSignal } = {}
  ): Promise<Outcome> {
    const args = ['promote', '--ticket', params.ticket.trim(), '--target', params.target.trim()];
    if (params.source?.trim()) {
      args.push('--source', params.source.trim());
    }
    if (params.commits && params.commits.length > 0) {
      args.push('--commits', params.commits.join(','));
    }
    args.push('--yes', '--json', '--events');

    const res = await this.exec(this.binary, args, {
      cwd,
      onEvent: options.onEvent,
      signal: options.signal,
    });
    return this.parseOutcome('promote', res);
  }

  /**
   * Runs `deploydeck resume --run ID [--action ACTION] [--confirm-recreate] [--allow-unvalidated] --json --events`.
   * Streams NDJSON phase events from stderr via `onEvent` and returns the final stdout Outcome.
   */
  async resume(
    cwd: string,
    params: ResumeParams,
    options: { onEvent?: (event: ProgressEvent) => void; signal?: AbortSignal } = {}
  ): Promise<Outcome> {
    const args = ['resume', '--run', params.runId.trim()];
    if (params.action) {
      args.push('--action', params.action);
    }
    if (params.confirmRecreate) {
      args.push('--confirm-recreate');
    }
    if (params.allowUnvalidated) {
      args.push('--allow-unvalidated');
    }
    args.push('--json', '--events');

    const res = await this.exec(this.binary, args, {
      cwd,
      onEvent: options.onEvent,
      signal: options.signal,
    });
    return this.parseOutcome('resume', res);
  }

  private parseOutcome(command: string, res: RawCommandResult): Outcome {
    const parsed = parseJson<Outcome>(res.stdout);
    if (parsed && typeof parsed.status === 'string') {
      return parsed;
    }
    return {
      status: 'error',
      error: this.formatUnexpectedError(command, res),
    };
  }

  private formatUnexpectedError(command: string, res: RawCommandResult): string {
    const detail = (res.stderr || res.stdout || '').trim();
    if (detail) {
      return `deploydeck ${command} failed (exit ${res.exitCode ?? 'unknown'}): ${detail}`;
    }
    return `deploydeck ${command} failed with exit code ${res.exitCode ?? 'unknown'}.`;
  }

  private exec(command: string, args: string[], options: RunCommandOptions = {}): Promise<RawCommandResult> {
    return new Promise((resolve, reject) => {
      const child = spawn(command, args, {
        cwd: options.cwd,
        env: process.env,
        stdio: ['ignore', 'pipe', 'pipe'],
      });

      let stdout = '';
      let stderr = '';
      let stderrLineBuffer = '';
      let settled = false;

      const onAbort = () => {
        if (!child.killed) {
          child.kill('SIGINT');
        }
      };

      if (options.signal) {
        if (options.signal.aborted) {
          onAbort();
        } else {
          options.signal.addEventListener('abort', onAbort, { once: true });
        }
      }

      const cleanup = () => {
        if (options.signal) {
          options.signal.removeEventListener('abort', onAbort);
        }
      };

      child.stdout.setEncoding('utf8');
      child.stdout.on('data', (chunk: string) => {
        stdout += chunk;
      });

      child.stderr.setEncoding('utf8');
      child.stderr.on('data', (chunk: string) => {
        stderr += chunk;
        if (!options.onEvent) {
          return;
        }
        stderrLineBuffer += chunk;
        const lines = stderrLineBuffer.split(/\r?\n/);
        stderrLineBuffer = lines.pop() ?? '';
        for (const line of lines) {
          const event = parseEventLine(line);
          if (event) {
            options.onEvent(event);
          }
        }
      });

      child.on('error', (err) => {
        if (settled) {
          return;
        }
        settled = true;
        cleanup();
        reject(err);
      });

      child.on('close', (exitCode) => {
        if (settled) {
          return;
        }
        settled = true;
        cleanup();
        if (options.onEvent && stderrLineBuffer.trim().length > 0) {
          const event = parseEventLine(stderrLineBuffer);
          if (event) {
            options.onEvent(event);
          }
        }
        resolve({ exitCode, stdout, stderr });
      });
    });
  }
}
