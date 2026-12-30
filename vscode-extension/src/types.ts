// TypeScript definitions matching DeployDeck CLI JSON and NDJSON contracts.

export interface JsonError {
  error: string;
}

// --- deploydeck doctor --json ---

export type DoctorCheckStatus = 'OK' | 'warning' | 'blocking' | string;

export interface DoctorCheck {
  name: string;
  status: DoctorCheckStatus;
  detail: string;
  fixCommand?: string;
}

export interface DoctorResult {
  blocking: boolean;
  checks: DoctorCheck[];
}

// --- deploydeck runs list --json ---

export interface RunView {
  id: string;
  ticket?: string;
  target?: string;
  org?: string;
  mode: 'promotion' | 'delta' | 'validate' | string;
  status?: string;
  phase?: string;
  holdPoint?: string;
  jobId?: string;
  prUrl?: string;
  createdAt: string;
  updatedAt: string;
  auto: boolean;
}

export interface RunsListResult {
  runs: RunView[];
}

// --- deploydeck discover --json ---

export interface CandidateBranch {
  name: string;
  remote: boolean;
}

export interface DiscoverTarget {
  environment: string;
  branch: string;
  org?: string;
  testLevel?: string;
  sandboxResolved: boolean;
  auto: boolean;
}

export type CommitEquivalence = 'pending' | 'sha' | 'cherry' | 'patch_id';

export interface DiscoverCommit {
  sha: string;
  shortSha: string;
  subject: string;
  author: string;
  date: string;
  merge: boolean;
  alreadyApplied: boolean;
  selectable: boolean;
  equivalence?: CommitEquivalence;
}

export interface DiscoverResult {
  gitRoot: string;
  projectDir: string;
  artifactsRoot: string;
  configDir: string;
  configPath: string;
  currentBranch?: string;
  suggestedTicket?: string;
  ticket?: string;
  target?: string;
  sourceBranch?: string;
  candidateBranches: CandidateBranch[];
  targets: DiscoverTarget[];
  commits: DiscoverCommit[];
  warnings: string[];
}

// --- deploydeck plan / promote / resume --json ---

export type OutcomeStatus =
  | 'planned'
  | 'delivered'
  | 'delivered_without_pr'
  | 'held'
  | 'validation_failed'
  | 'canceled'
  | 'aborted'
  | 'error';

export type ResumeAction = 'continue' | 'abort' | 'reuse' | 'recreate' | 'override';

export type StepStatus = 'pending' | 'running' | 'done' | 'held' | 'failed';

export interface OutcomeCommit {
  sha: string;
  shortSha?: string;
  subject?: string;
}

export interface OutcomeStep {
  label: string;
  status: StepStatus;
}

export interface OutcomePackageType {
  name: string;
  members: number;
}

export interface OutcomePackage {
  types: OutcomePackageType[];
  destructiveTypes?: OutcomePackageType[];
  sensitiveTypes?: string[];
  outsideSourceDirs?: string[];
  empty: boolean;
}

export interface OutcomeRuleDelta {
  file: string;
  engine: string;
  rule: string;
  before: number;
  after: number;
  delta: number;
}

export interface OutcomeViolation {
  file: string;
  engine: string;
  rule: string;
  severity: number;
  line: number;
  column?: number;
  message: string;
}

export interface OutcomeCodeAnalyzer {
  passed: boolean;
  affectedFiles: number;
  targetScannedFiles: number;
  increased?: OutcomeRuleDelta[];
  violations?: OutcomeViolation[];
}

export interface OutcomeProfilePermissionDiff {
  file: string;
  category: string;
  name: string;
  kind: string;
  detail: string;
}

export interface OutcomeProfileGuard {
  profilesScanned: number;
  changes?: OutcomeProfilePermissionDiff[];
}

export interface ValidationComponentFailure {
  component: string;
  type?: string;
  message: string;
  file?: string;
  line?: number;
  column?: number;
  problemType?: string;
}

export interface ValidationTestFailure {
  class: string;
  method?: string;
  message: string;
  stackTrace?: string;
}

export interface ValidationCoverageWarning {
  name?: string;
  message: string;
}

export interface ValidationSummary {
  status: string;
  summary?: string;
  hint?: string;
  componentsTotal: number;
  componentsDeployed: number;
  componentErrors: number;
  testsTotal: number;
  testsCompleted: number;
  testErrors: number;
  componentFailures?: ValidationComponentFailure[];
  testFailures?: ValidationTestFailure[];
  coverageWarnings?: ValidationCoverageWarning[];
  errorMessage?: string;
  errorStatusCode?: string;
  canceledBy?: string;
  timedOut?: boolean;
}

export interface Outcome {
  status: OutcomeStatus;
  ticket?: string;
  target?: string;
  org?: string;
  promotionBranch?: string;
  commits?: OutcomeCommit[];
  warnings?: string[];
  steps?: OutcomeStep[];
  screen?: string;
  holdReason?: string;
  allowedActions?: ResumeAction[];
  requires?: string[];
  conflictedFiles?: string[];
  runId?: string;
  jobId?: string;
  prUrl?: string;
  compareUrl?: string;
  reportPath?: string;
  branch?: string;
  error?: string;
  mode?: string;
  packageXmlPath?: string;
  destructiveChangesPath?: string;
  package?: OutcomePackage;
  codeAnalyzer?: OutcomeCodeAnalyzer;
  profileGuard?: OutcomeProfileGuard;
  validation?: ValidationSummary;
}

// --- NDJSON progress events (--events on stderr) ---

export interface ProgressEvent {
  type: 'phase';
  phase: string;
  status: 'running' | OutcomeStatus | string;
  message?: string;
  runId?: string;
  steps?: OutcomeStep[];
  timestamp: string;
}

// --- CLI availability ---

export interface CliAvailability {
  available: boolean;
  binary: string;
  version?: string;
  error?: string;
}

// --- Extension <-> Webview protocol ---

export interface PromotionParams {
  ticket: string;
  target: string;
  source?: string;
  commits?: string[];
}

export interface ResumeParams {
  runId: string;
  action?: ResumeAction;
  confirmRecreate?: boolean;
  allowUnvalidated?: boolean;
}

export type WebviewToExtensionMessage =
  | { type: 'ready' }
  | { type: 'retryCheck' }
  | { type: 'showInstallInstructions' }
  | { type: 'copyText'; text: string }
  | { type: 'openUrl'; url: string }
  | { type: 'refreshAll' }
  | { type: 'runDoctor' }
  | { type: 'loadRuns' }
  | { type: 'discover'; ticket?: string; target?: string; source?: string }
  | { type: 'plan'; params: PromotionParams }
  | { type: 'promote'; params: PromotionParams }
  | { type: 'resume'; params: ResumeParams }
  | { type: 'cancelActiveOperation' };

export type ExtensionToWebviewMessage =
  | { type: 'state'; state: ExtensionState }
  | { type: 'event'; event: ProgressEvent }
  | { type: 'showInstallModal'; visible: boolean }
  | { type: 'toast'; level: 'info' | 'warn' | 'error'; message: string };

export interface ExtensionState {
  phase: 'checking' | 'missing' | 'no-workspace' | 'ready';
  cli: CliAvailability | null;
  workspacePath: string | null;
  showInstallInstructions: boolean;
  doctor: DoctorResult | null;
  doctorError: string | null;
  doctorLoading: boolean;
  runs: RunView[];
  runsError: string | null;
  runsLoading: boolean;
  discover: DiscoverResult | null;
  discoverError: string | null;
  discoverLoading: boolean;
  planOutcome: Outcome | null;
  planLoading: boolean;
  activeOp: 'promote' | 'resume' | null;
  activeOutcome: Outcome | null;
  events: ProgressEvent[];
  generalError: string | null;
}
