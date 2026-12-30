(function () {
  // @ts-check
  const vscode = acquireVsCodeApi();

  const INSTALL_COMMANDS = [
    {
      label: 'macOS (Homebrew cask)',
      command: 'brew install malavolta/tap/deploydeck',
    },
    {
      label: 'Windows (Scoop)',
      command: 'scoop bucket add deploydeck https://github.com/malavolta/scoop-bucket && scoop install deploydeck',
    },
    {
      label: 'Linux (Go)',
      command: 'go install github.com/malavolta/DeployDeck/cmd/deploydeck@latest',
    },
  ];

  const ACTION_LABELS = {
    continue: 'Continue',
    abort: 'Abort',
    reuse: 'Reuse Branch',
    recreate: 'Recreate Branch',
    override: 'Override Empty Package',
  };

  /** @type {any} */
  let state = {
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

  // Local UI state (persisted across re-renders)
  let activeTab = 'promote'; // 'promote' | 'runs' | 'doctor'
  let formTicket = '';
  let formTarget = '';
  let formSource = '';
  /** @type {Set<string>} */
  let selectedCommits = new Set();
  let lastDiscoverKey = '';
  let confirmRecreate = false;
  let allowUnvalidated = false;
  let lastOutcomeRunId = '';
  let activityLogOpen = false;

  const root = document.getElementById('app');

  /**
   * Safe DOM builder: never injects untrusted HTML strings.
   * @param {string} tag
   * @param {Record<string, any> | null} attrs
   * @param {...any} children
   */
  function el(tag, attrs, ...children) {
    const node = document.createElement(tag);
    if (attrs) {
      for (const [k, v] of Object.entries(attrs)) {
        if (v === undefined || v === null || v === false) {
          continue;
        }
        if (k === 'className') {
          node.className = v;
        } else if (k === 'text') {
          node.textContent = String(v);
        } else if (k.startsWith('on') && typeof v === 'function') {
          node.addEventListener(k.slice(2).toLowerCase(), v);
        } else if (k === 'checked' || k === 'disabled' || k === 'selected' || k === 'value') {
          node[k] = v;
        } else {
          node.setAttribute(k, v === true ? '' : String(v));
        }
      }
    }
    for (const child of children.flat()) {
      if (child === undefined || child === null || child === false) {
        continue;
      }
      if (typeof child === 'string' || typeof child === 'number') {
        node.appendChild(document.createTextNode(String(child)));
      } else {
        node.appendChild(child);
      }
    }
    return node;
  }

  function isSafeHttpUrl(url) {
    if (typeof url !== 'string') {
      return false;
    }
    try {
      const parsed = new URL(url);
      return parsed.protocol === 'https:' || parsed.protocol === 'http:';
    } catch {
      return false;
    }
  }

  function statusBadgeClass(status) {
    switch (status) {
      case 'delivered':
      case 'planned':
      case 'OK':
      case 'Succeeded':
      case 'done':
        return 'badge badge-ok';
      case 'held':
      case 'delivered_without_pr':
      case 'warning':
      case 'Partial':
        return 'badge badge-warn';
      case 'validation_failed':
      case 'error':
      case 'blocking':
      case 'Failed':
      case 'failed':
        return 'badge badge-err';
      case 'canceled':
      case 'aborted':
      case 'running':
        return 'badge badge-info';
      default:
        return 'badge';
    }
  }

  function formatDate(iso) {
    if (!iso) {
      return '';
    }
    const d = new Date(iso);
    if (Number.isNaN(d.getTime())) {
      return iso;
    }
    return d.toLocaleString(undefined, {
      month: 'short',
      day: 'numeric',
      hour: '2-digit',
      minute: '2-digit',
    });
  }

  function formatEventTime(iso) {
    if (!iso) {
      return '';
    }
    const d = new Date(iso);
    if (Number.isNaN(d.getTime())) {
      return '';
    }
    return d.toLocaleTimeString(undefined, {
      hour12: false,
      hour: '2-digit',
      minute: '2-digit',
      second: '2-digit',
    });
  }

  function syncFormFromDiscover(discover) {
    if (!discover) {
      return;
    }
    const key = JSON.stringify({
      ticket: discover.ticket || '',
      target: discover.target || '',
      source: discover.sourceBranch || '',
      commits: (discover.commits || []).map((c) => c.sha + ':' + (c.selectable ? '1' : '0')),
    });
    if (key === lastDiscoverKey) {
      return;
    }
    lastDiscoverKey = key;

    const prevTicket = formTicket;
    if (!formTicket) {
      formTicket = discover.ticket || discover.suggestedTicket || '';
    }
    if (discover.target) {
      formTarget = discover.target;
    } else if (!formTarget && discover.targets && discover.targets.length > 0) {
      const firstValid = discover.targets.find((t) => t.sandboxResolved) || discover.targets[0];
      formTarget = firstValid.branch;
    }
    const candidateNames = new Set(
      (discover.candidateBranches || []).map((b) => b.name.replace(/^origin\//, ''))
    );
    if (discover.sourceBranch) {
      formSource = discover.sourceBranch;
    } else if (discover.candidateBranches && discover.candidateBranches.length === 1) {
      formSource = discover.candidateBranches[0].name;
    } else if (
      formSource &&
      (candidateNames.size > 0 || (discover.ticket && discover.ticket !== prevTicket)) &&
      !candidateNames.has(formSource.replace(/^origin\//, ''))
    ) {
      formSource = '';
    }

    selectedCommits = new Set();
    for (const c of discover.commits || []) {
      if (c.selectable) {
        selectedCommits.add(c.sha);
      }
    }
  }

  function renderInstallInstructions() {
    return el(
      'div',
      { className: 'card' },
      el('h2', { text: 'Install Instructions' }),
      INSTALL_COMMANDS.map((item) =>
        el(
          'div',
          { className: 'install-item' },
          el(
            'div',
            { className: 'install-label' },
            el('span', { text: item.label }),
            el('button', {
              className: 'ghost',
              text: 'Copy',
              onClick: () => vscode.postMessage({ type: 'copyText', text: item.command }),
            })
          ),
          el('pre', { className: 'code-block', text: item.command })
        )
      ),
      el('p', {
        className: 'muted',
        text: 'After installing, click Retry below. If deploydeck is outside your default PATH, configure deploydeck.binaryPath in VS Code settings.',
      })
    );
  }

  function renderMissingScreen() {
    return el(
      'div',
      { className: 'onboarding' },
      el('h1', { text: 'DeployDeck CLI not found' }),
      el('p', {
        className: 'muted',
        text: `Could not run "${state.cli?.binary || 'deploydeck'} --version". Install the CLI to start promoting Salesforce commits from VS Code.`,
      }),
      state.cli?.error
        ? el('div', { className: 'card card-err' }, el('div', { className: 'mono', text: state.cli.error }))
        : null,
      el(
        'div',
        { className: 'btn-row' },
        el('button', {
          text: state.showInstallInstructions ? 'Hide Install Instructions' : 'Install Instructions',
          onClick: () => vscode.postMessage({ type: 'showInstallInstructions' }),
        }),
        el('button', {
          className: 'secondary',
          text: 'Retry',
          onClick: () => vscode.postMessage({ type: 'retryCheck' }),
        })
      ),
      state.showInstallInstructions ? el('div', { className: 'mt-10' }, renderInstallInstructions()) : null
    );
  }

  function renderNoWorkspace() {
    return el(
      'div',
      { className: 'onboarding' },
      el('h1', { text: 'No workspace open' }),
      el('p', {
        className: 'muted',
        text: 'Open a Salesforce Git repository containing deploydeck.yaml to use DeployDeck.',
      }),
      el(
        'div',
        { className: 'btn-row' },
        el('button', {
          className: 'secondary',
          text: 'Retry',
          onClick: () => vscode.postMessage({ type: 'retryCheck' }),
        })
      )
    );
  }

  function renderHeader() {
    return el(
      'div',
      { className: 'header' },
      el(
        'div',
        { className: 'header-title' },
        el('h1', { text: 'DeployDeck' }),
        state.cli?.version ? el('span', { className: 'version-pill', text: state.cli.version.replace(/^deploydeck\s+version\s+/i, '') }) : null
      ),
      el(
        'div',
        { className: 'header-actions' },
        el('button', {
          className: 'ghost',
          text: 'Refresh',
          disabled: Boolean(state.activeOp),
          onClick: () => vscode.postMessage({ type: 'refreshAll' }),
        })
      )
    );
  }

  function doctorDotClass() {
    if (!state.doctor) {
      return state.doctorError ? 'dot dot-err' : null;
    }
    if (state.doctor.blocking) {
      return 'dot dot-err';
    }
    if (state.doctor.checks.some((c) => c.status === 'warning')) {
      return 'dot dot-warn';
    }
    return 'dot dot-ok';
  }

  function runsDotClass() {
    if (state.runs.some((r) => Boolean(r.holdPoint))) {
      return 'dot dot-warn';
    }
    return null;
  }

  function renderTabs() {
    const tabs = [
      { id: 'promote', label: 'Promote', dot: state.activeOp ? 'dot dot-info' : state.activeOutcome?.status === 'held' ? 'dot dot-warn' : null },
      { id: 'runs', label: `Runs${state.runs.length ? ` (${state.runs.length})` : ''}`, dot: runsDotClass() },
      { id: 'doctor', label: 'Doctor', dot: doctorDotClass() },
    ];
    return el(
      'div',
      { className: 'tabs' },
      tabs.map((t) =>
        el(
          'button',
          {
            className: activeTab === t.id ? 'tab active' : 'tab',
            onClick: () => {
              activeTab = t.id;
              render();
            },
          },
          t.dot ? el('span', { className: t.dot }) : null,
          t.label
        )
      )
    );
  }

  function getSelectedTargetMeta() {
    const targets = state.discover?.targets || [];
    return targets.find((t) => t.branch === formTarget) || null;
  }

  function getSelectedCommitsArg() {
    const commits = state.discover?.commits || [];
    if (commits.length === 0) {
      return undefined;
    }
    const chosen = commits.filter((c) => c.selectable && selectedCommits.has(c.sha)).map((c) => c.sha);
    return chosen.length > 0 ? chosen : undefined;
  }

  function buildPromotionParams() {
    return {
      ticket: formTicket.trim(),
      target: formTarget.trim(),
      source: formSource.trim() || undefined,
      commits: getSelectedCommitsArg(),
    };
  }

  function triggerDiscover(overrides) {
    const t = overrides?.ticket !== undefined ? overrides.ticket : formTicket;
    const tgt = overrides?.target !== undefined ? overrides.target : formTarget;
    const src = overrides?.source !== undefined ? overrides.source : formSource;
    vscode.postMessage({
      type: 'discover',
      ticket: t.trim() || undefined,
      target: tgt.trim() || undefined,
      source: src.trim() || undefined,
    });
  }

  function renderPromoteForm() {
    const discover = state.discover;
    const targets = discover?.targets || [];
    const candidates = discover?.candidateBranches || [];
    const commits = discover?.commits || [];
    const targetMeta = getSelectedTargetMeta();
    const busy = Boolean(state.activeOp);

    const uniqueCandidateNames = [];
    const seen = new Set();
    for (const b of candidates) {
      const clean = b.name.replace(/^origin\//, '');
      if (!seen.has(clean)) {
        seen.add(clean);
        uniqueCandidateNames.push(clean);
      }
    }
    if (formSource && !seen.has(formSource.replace(/^origin\//, ''))) {
      uniqueCandidateNames.unshift(formSource.replace(/^origin\//, ''));
    }

    const selectableCommits = commits.filter((c) => c.selectable);
    const allSelectableChecked =
      selectableCommits.length > 0 && selectableCommits.every((c) => selectedCommits.has(c.sha));

    const canSubmit = Boolean(formTicket.trim() && formTarget.trim()) && !busy;
    const noCommitsSelected = commits.length > 0 && selectedCommits.size === 0;

    return el(
      'div',
      { className: 'card stack' },
      el(
        'div',
        { className: 'row' },
        el('h2', { text: 'Promotion' }),
        state.discoverLoading
          ? el('span', { className: 'muted' }, el('span', { className: 'spinner' }), 'Discovering…')
          : el('button', {
              className: 'ghost',
              text: 'Reload',
              disabled: busy,
              onClick: () => triggerDiscover(),
            })
      ),
      state.discoverError
        ? el('div', { className: 'card card-err m-0' }, el('div', { className: 'muted', text: state.discoverError }))
        : null,
      discover?.currentBranch
        ? el(
            'div',
            { className: 'muted' },
            'Current branch: ',
            el('span', { className: 'mono', text: discover.currentBranch }),
            discover.suggestedTicket ? ` · suggested: ${discover.suggestedTicket}` : ''
          )
        : null,
      el(
        'div',
        { className: 'field-row' },
        el(
          'label',
          { className: 'field' },
          'Ticket',
          el('input', {
            type: 'text',
            value: formTicket,
            placeholder: 'e.g. PROJ-123',
            disabled: busy,
            onInput: (e) => {
              formTicket = e.target.value;
            },
            onKeyDown: (e) => {
              if (e.key === 'Enter') {
                formSource = '';
                triggerDiscover({ source: '' });
              }
            },
          })
        ),
        el(
          'label',
          { className: 'field' },
          'Target',
          targets.length > 0
            ? el(
                'select',
                {
                  disabled: busy,
                  onChange: (e) => {
                    formTarget = e.target.value;
                    triggerDiscover({ target: formTarget });
                  },
                },
                el('option', { value: '', text: 'Select target…', selected: !formTarget }),
                targets.map((t) => {
                  const flags = [];
                  if (t.org) {
                    flags.push(t.org);
                  }
                  if (!t.auto) {
                    flags.push('manual');
                  }
                  if (!t.sandboxResolved) {
                    flags.push('no sandbox');
                  }
                  const label = flags.length ? `${t.branch} (${flags.join(', ')})` : t.branch;
                  return el('option', { value: t.branch, text: label, selected: formTarget === t.branch });
                })
              )
            : el('input', {
                type: 'text',
                value: formTarget,
                placeholder: 'e.g. UAT',
                disabled: busy,
                onInput: (e) => {
                  formTarget = e.target.value;
                },
              })
        )
      ),
      el(
        'label',
        { className: 'field' },
        'Source branch',
        uniqueCandidateNames.length > 0
          ? el(
              'select',
              {
                disabled: busy,
                onChange: (e) => {
                  formSource = e.target.value;
                  triggerDiscover({ source: formSource });
                },
              },
              el('option', { value: '', text: 'Auto (if single match)', selected: !formSource }),
              uniqueCandidateNames.map((name) =>
                el('option', { value: name, text: name, selected: formSource.replace(/^origin\//, '') === name })
              )
            )
          : el('input', {
              type: 'text',
              value: formSource,
              placeholder: 'Optional source branch',
              disabled: busy,
              onInput: (e) => {
                formSource = e.target.value;
              },
            })
      ),
      targetMeta && !targetMeta.auto
        ? el('div', {
            className: 'muted text-warn',
            text: `Target "${targetMeta.branch}" is configured as manual mode; headless promote will refuse it (use Plan preview or the TUI).`,
          })
        : null,
      discover?.warnings?.length
        ? el(
            'ul',
            { className: 'warn-list text-warn' },
            discover.warnings.map((w) => el('li', { text: w }))
          )
        : null,
      commits.length > 0
        ? el(
            'div',
            null,
            el(
              'div',
              { className: 'row mb-4' },
              el('span', { className: 'muted', text: `Commits (${selectedCommits.size}/${selectableCommits.length} selected)` }),
              selectableCommits.length > 0
                ? el('button', {
                    className: 'ghost',
                    text: allSelectableChecked ? 'Clear' : 'Select all',
                    disabled: busy,
                    onClick: () => {
                      if (allSelectableChecked) {
                        selectedCommits.clear();
                      } else {
                        for (const c of selectableCommits) {
                          selectedCommits.add(c.sha);
                        }
                      }
                      render();
                    },
                  })
                : null
            ),
            el(
              'div',
              { className: 'commit-list' },
              commits.map((c) => {
                const checked = c.selectable && selectedCommits.has(c.sha);
                const badgeText = c.merge
                  ? 'merge'
                  : c.alreadyApplied
                  ? `applied${c.equivalence ? ` (${c.equivalence})` : ''}`
                  : c.equivalence === 'pending'
                  ? 'pending'
                  : null;
                return el(
                  'label',
                  { className: c.selectable ? 'commit-item' : 'commit-item commit-item-disabled' },
                  el('input', {
                    type: 'checkbox',
                    checked,
                    disabled: busy || !c.selectable,
                    onChange: (e) => {
                      if (e.target.checked) {
                        selectedCommits.add(c.sha);
                      } else {
                        selectedCommits.delete(c.sha);
                      }
                      render();
                    },
                  }),
                  el(
                    'div',
                    { className: 'commit-meta' },
                    el('div', { className: 'commit-subject', text: c.subject || c.shortSha }),
                    el(
                      'div',
                      { className: 'commit-sub' },
                      el('span', { className: 'mono', text: c.shortSha || c.sha.slice(0, 7) }),
                      c.author ? ` · ${c.author}` : '',
                      c.date ? ` · ${formatDate(c.date)}` : '',
                      badgeText ? ' ' : null,
                      badgeText
                        ? el('span', {
                            className: c.alreadyApplied ? 'badge badge-ok' : c.merge ? 'badge' : 'badge badge-info',
                            text: badgeText,
                          })
                        : null
                    )
                  )
                );
              })
            )
          )
        : formTicket && !state.discoverLoading
        ? el('div', { className: 'muted', text: 'No candidate commits discovered yet for the current filters.' })
        : null,
      el(
        'div',
        { className: 'btn-row' },
        el('button', {
          className: 'secondary',
          disabled: !canSubmit || state.planLoading || noCommitsSelected,
          text: state.planLoading ? 'Planning…' : 'Preview Plan',
          onClick: () => vscode.postMessage({ type: 'plan', params: buildPromotionParams() }),
        }),
        el('button', {
          disabled: !canSubmit || noCommitsSelected,
          text: busy && state.activeOp === 'promote' ? 'Promoting…' : 'Promote',
          onClick: () => {
            confirmRecreate = false;
            allowUnvalidated = false;
            vscode.postMessage({ type: 'promote', params: buildPromotionParams() });
          },
        })
      )
    );
  }

  function renderValidationSummary(v) {
    if (!v) {
      return null;
    }
    return el(
      'div',
      { className: 'section-divider' },
      el(
        'div',
        { className: 'row' },
        el('strong', { text: 'Validation' }),
        el('span', { className: statusBadgeClass(v.status), text: v.status + (v.timedOut ? ' (timeout)' : '') })
      ),
      v.summary ? el('div', { className: 'muted', text: v.summary }) : null,
      v.hint ? el('div', { className: 'muted', text: `Hint: ${v.hint}` }) : null,
      el('div', {
        className: 'muted',
        text: `Components: ${v.componentsDeployed}/${v.componentsTotal} (errors: ${v.componentErrors}) · Tests: ${v.testsCompleted}/${v.testsTotal} (errors: ${v.testErrors})`,
      }),
      v.componentFailures?.length
        ? el(
            'div',
            { className: 'mt-4' },
            el('div', { className: 'muted', text: 'Component failures:' }),
            el(
              'ul',
              { className: 'plain-list' },
              v.componentFailures.slice(0, 10).map((f) =>
                el('li', { text: `${f.component}${f.type ? ` (${f.type})` : ''}: ${f.message}` })
              )
            )
          )
        : null,
      v.testFailures?.length
        ? el(
            'div',
            { className: 'mt-4' },
            el('div', { className: 'muted', text: 'Test failures:' }),
            el(
              'ul',
              { className: 'plain-list' },
              v.testFailures.slice(0, 10).map((f) =>
                el('li', { text: `${f.class}${f.method ? `.${f.method}` : ''}: ${f.message}` })
              )
            )
          )
        : null,
      v.errorMessage
        ? el('div', { className: 'muted text-err', text: `${v.errorStatusCode ? `(${v.errorStatusCode}) ` : ''}${v.errorMessage}` })
        : null
    );
  }

  function renderCodeAnalyzer(ca) {
    if (!ca) {
      return null;
    }
    return el(
      'div',
      { className: 'section-divider' },
      el(
        'div',
        { className: 'row' },
        el('strong', { text: 'Code Analyzer' }),
        el('span', { className: ca.passed ? 'badge badge-ok' : 'badge badge-err', text: ca.passed ? 'Passed' : 'Blocked' })
      ),
      el('div', { className: 'muted', text: `Affected files: ${ca.affectedFiles} (target scanned: ${ca.targetScannedFiles})` }),
      ca.violations?.length
        ? el(
            'ul',
            { className: 'plain-list' },
            ca.violations.slice(0, 10).map((v) =>
              el('li', { text: `${v.file}:${v.line} [sev ${v.severity}] ${v.rule}: ${v.message}` })
            )
          )
        : null
    );
  }

  function renderProfileGuard(pg) {
    if (!pg) {
      return null;
    }
    return el(
      'div',
      { className: 'section-divider' },
      el('strong', { text: `Profile Guard (${pg.profilesScanned} scanned)` }),
      pg.changes?.length
        ? el(
            'ul',
            { className: 'plain-list' },
            pg.changes.slice(0, 10).map((ch) =>
              el('li', { text: `${ch.file} · ${ch.category} · ${ch.name}: ${ch.kind} (${ch.detail})` })
            )
          )
        : null
    );
  }

  const OUTCOME_LABELS = {
    delivered: 'Delivered',
    planned: 'Plan Ready',
    delivered_without_pr: 'Delivered (No PR)',
    held: 'Action Required',
    validation_failed: 'Validation Failed',
    canceled: 'Canceled',
    aborted: 'Aborted',
    error: 'Error',
  };

  function statusLabel(status) {
    return OUTCOME_LABELS[status] || String(status || '').replace(/_/g, ' ');
  }

  function stepGlyph(status) {
    switch (status) {
      case 'done':
        return '✓';
      case 'held':
        return '!';
      case 'failed':
        return '✗';
      case 'running':
        return null;
      default:
        return '○';
    }
  }

  function getLatestSteps() {
    const latestWithSteps = [...state.events].reverse().find((ev) => Array.isArray(ev.steps) && ev.steps.length > 0);
    return latestWithSteps?.steps || state.activeOutcome?.steps || [];
  }

  function renderProgressStepperCard() {
    const steps = getLatestSteps();
    if (!state.activeOp && steps.length === 0) {
      return null;
    }

    const total = steps.length;
    const doneCount = steps.filter((s) => s.status === 'done').length;
    const heldStep = steps.find((s) => s.status === 'held');
    const failedStep = steps.find((s) => s.status === 'failed');
    const runningStep = steps.find((s) => s.status === 'running');

    let barTone = 'progress-info';
    let summaryText = `${doneCount} of ${total} steps completed`;
    let titleText = 'Progress';
    if (state.activeOp) {
      barTone = 'progress-info';
      titleText = state.activeOp === 'promote' ? 'Promoting…' : 'Resuming…';
      summaryText = runningStep ? `${runningStep.label} (${doneCount}/${total})` : `${doneCount} of ${total} steps`;
    } else if (failedStep || state.activeOutcome?.status === 'error' || state.activeOutcome?.status === 'validation_failed') {
      barTone = 'progress-err';
      titleText = 'Stopped with Errors';
    } else if (heldStep || state.activeOutcome?.status === 'held') {
      barTone = 'progress-warn';
      titleText = 'Waiting for Your Action';
      summaryText = `${doneCount} of ${total} steps · paused on ${heldStep ? heldStep.label : 'check'}`;
    } else if (total > 0 && doneCount === total) {
      barTone = 'progress-ok';
      titleText = 'Completed';
      summaryText = `All ${total} steps completed`;
    }

    const pct = total > 0 ? Math.round((doneCount / total) * 100) : 0;
    const cardTone =
      barTone === 'progress-err'
        ? 'card progress-card card-err'
        : barTone === 'progress-warn'
        ? 'card progress-card card-warn'
        : barTone === 'progress-ok'
        ? 'card progress-card card-ok'
        : 'card progress-card';

    return el(
      'div',
      { className: cardTone },
      el(
        'div',
        { className: 'row progress-header' },
        el(
          'div',
          { className: 'progress-title-wrap' },
          state.activeOp ? el('span', { className: 'spinner' }) : null,
          el('h2', { className: 'm-0', text: titleText })
        ),
        el(
          'div',
          { className: 'progress-right' },
          total > 0 ? el('span', { className: 'progress-pct', text: `${pct}%` }) : null,
          state.activeOp
            ? el('button', {
                className: 'ghost',
                text: 'Stop',
                onClick: () => vscode.postMessage({ type: 'cancelActiveOperation' }),
              })
            : null
        )
      ),
      total > 0
        ? el(
            'div',
            { className: 'progress-track-wrap' },
            el('progress', {
              className: `progress-bar ${barTone}`,
              value: String(doneCount),
              max: String(total),
            }),
            el('div', { className: 'progress-summary', text: summaryText })
          )
        : state.activeOp
        ? el('div', { className: 'muted mt-4', text: 'Starting promotion workflow…' })
        : null,
      steps.length > 0
        ? el(
            'div',
            { className: 'stepper' },
            steps.map((s) => {
              const glyph = stepGlyph(s.status);
              return el(
                'div',
                { className: `step-chip step-chip-${s.status}` },
                s.status === 'running'
                  ? el('span', { className: 'spinner step-spinner' })
                  : el('span', { className: 'step-glyph', text: glyph }),
                el('span', { className: 'step-label', text: s.label })
              );
            })
          )
        : null
    );
  }

  function renderActivityLogCard() {
    if (state.events.length === 0) {
      return null;
    }
    return el(
      'details',
      {
        className: 'card log-card',
        open: activityLogOpen,
        onToggle: (e) => {
          activityLogOpen = Boolean(e.target.open);
        },
      },
      el(
        'summary',
        { className: 'log-summary' },
        el('span', { className: 'log-title', text: 'Activity Log' }),
        el('span', { className: 'log-count', text: `${state.events.length} event${state.events.length === 1 ? '' : 's'}` })
      ),
      el(
        'div',
        { className: 'events-log' },
        state.events.map((ev) =>
          el(
            'div',
            { className: 'event-line' },
            el('span', { className: 'event-time', text: formatEventTime(ev.timestamp) }),
            el('span', { className: 'event-phase', text: ev.phase }),
            el('span', { className: `event-status step-${ev.status}`, text: ev.status }),
            ev.message ? el('span', { className: 'event-msg', text: ev.message }) : null
          )
        )
      )
    );
  }

  function renderOutcomeCard(title, outcome, options) {
    if (!outcome) {
      return null;
    }
    const isPlan = Boolean(options?.isPlan);
    const cardClass =
      outcome.status === 'delivered' || outcome.status === 'planned'
        ? 'card result-card card-ok'
        : outcome.status === 'held' || outcome.status === 'delivered_without_pr'
        ? 'card result-card card-warn'
        : outcome.status === 'error' || outcome.status === 'validation_failed'
        ? 'card result-card card-err'
        : 'card result-card';

    const metaItems = [];
    const addMeta = (k, v, mono) => {
      if (v) {
        metaItems.push(
          el(
            'div',
            { className: 'meta-cell' },
            el('div', { className: 'meta-label', text: k }),
            el('div', { className: mono ? 'meta-value mono' : 'meta-value', text: v })
          )
        );
      }
    };
    addMeta('Ticket', outcome.ticket, false);
    addMeta('Target', outcome.org ? `${outcome.target} (${outcome.org})` : outcome.target, false);
    addMeta('Promotion Branch', outcome.promotionBranch, true);
    addMeta('Run ID', outcome.runId, true);
    addMeta('Job ID', outcome.jobId, true);
    if (outcome.branch && outcome.branch !== outcome.promotionBranch) {
      addMeta('Current Branch', outcome.branch, true);
    }

    const actions = outcome.allowedActions || [];
    const requires = outcome.requires || [];
    const needsRecreateFlag = requires.includes('--confirm-recreate');
    const needsUnvalidatedFlag = requires.includes('--allow-unvalidated');

    if (outcome.runId && outcome.runId !== lastOutcomeRunId) {
      lastOutcomeRunId = outcome.runId;
      confirmRecreate = false;
      allowUnvalidated = false;
    }

    const primaryActions = actions.filter((a) => a === 'continue' || a === 'reuse' || a === 'override');
    const destructiveActions = actions.filter((a) => a === 'recreate' || a === 'abort');
    const otherActions = actions.filter((a) => !primaryActions.includes(a) && !destructiveActions.includes(a));

    const makeActionBtn = (action) => {
      const blockedByRecreate = action === 'recreate' && needsRecreateFlag && !confirmRecreate;
      const blockedByUnvalidated = action === 'continue' && needsUnvalidatedFlag && !allowUnvalidated;
      const btnClass =
        action === 'abort' || action === 'recreate'
          ? 'danger'
          : action === 'continue' || action === 'reuse' || action === 'override'
          ? ''
          : 'secondary';
      return el('button', {
        className: btnClass,
        disabled: Boolean(state.activeOp) || blockedByRecreate || blockedByUnvalidated,
        text: ACTION_LABELS[action] || action,
        onClick: () =>
          vscode.postMessage({
            type: 'resume',
            params: {
              runId: outcome.runId,
              action,
              confirmRecreate: action === 'recreate' && confirmRecreate ? true : undefined,
              allowUnvalidated: action === 'continue' && allowUnvalidated ? true : undefined,
            },
          }),
      });
    };

    const hasConsent =
      (actions.includes('recreate') && needsRecreateFlag) ||
      (actions.includes('continue') && needsUnvalidatedFlag);

    return el(
      'div',
      { className: cardClass },
      el(
        'div',
        { className: 'row result-header' },
        el('h2', { className: 'm-0', text: title }),
        el('span', { className: statusBadgeClass(outcome.status), text: statusLabel(outcome.status) })
      ),
      outcome.holdReason
        ? el('div', { className: 'callout callout-warn', text: outcome.holdReason })
        : null,
      outcome.error
        ? el('div', { className: 'callout callout-err', text: outcome.error })
        : null,
      metaItems.length ? el('div', { className: 'meta-grid' }, metaItems) : null,
      outcome.prUrl && isSafeHttpUrl(outcome.prUrl)
        ? el(
            'div',
            { className: 'mt-8' },
            el('button', {
              className: 'secondary',
              text: 'Open Pull Request',
              onClick: () => vscode.postMessage({ type: 'openUrl', url: outcome.prUrl }),
            })
          )
        : null,
      outcome.compareUrl && isSafeHttpUrl(outcome.compareUrl)
        ? el(
            'div',
            { className: 'mt-6' },
            el('a', {
              className: 'link',
              text: 'Open GitHub Compare URL',
              onClick: () => vscode.postMessage({ type: 'openUrl', url: outcome.compareUrl }),
            })
          )
        : null,
      outcome.commits?.length
        ? el(
            'div',
            { className: 'mt-8' },
            el('div', { className: 'section-label', text: `Commits (${outcome.commits.length})` }),
            el(
              'ul',
              { className: 'plain-list' },
              outcome.commits.map((c) =>
                el('li', { text: `${c.shortSha || c.sha.slice(0, 7)}  ${c.subject || ''}`.trim() })
              )
            )
          )
        : null,
      outcome.warnings?.length
        ? el(
            'div',
            { className: 'mt-8' },
            el('div', { className: 'section-label text-warn', text: 'Warnings' }),
            el(
              'ul',
              { className: 'warn-list text-warn' },
              outcome.warnings.map((w) => el('li', { text: w }))
            )
          )
        : null,
      outcome.conflictedFiles?.length
        ? el(
            'div',
            { className: 'mt-8' },
            el('div', { className: 'section-label', text: 'Conflicted files (resolve and stage them, then click Continue)' }),
            el(
              'ul',
              { className: 'plain-list mono' },
              outcome.conflictedFiles.map((f) => el('li', { text: f }))
            )
          )
        : null,
      renderCodeAnalyzer(outcome.codeAnalyzer),
      renderProfileGuard(outcome.profileGuard),
      renderValidationSummary(outcome.validation),
      !isPlan && outcome.status === 'held' && outcome.runId
        ? el(
            'div',
            { className: 'action-footer' },
            hasConsent
              ? el(
                  'div',
                  { className: 'consent-box' },
                  actions.includes('recreate') && needsRecreateFlag
                    ? el(
                        'label',
                        { className: 'checkbox-inline m-0' },
                        el('input', {
                          type: 'checkbox',
                          checked: confirmRecreate,
                          onChange: (e) => {
                            confirmRecreate = e.target.checked;
                            render();
                          },
                        }),
                        'I confirm deleting the existing promotion branch and closing its PR'
                      )
                    : null,
                  actions.includes('continue') && needsUnvalidatedFlag
                    ? el(
                        'label',
                        { className: 'checkbox-inline m-0' },
                        el('input', {
                          type: 'checkbox',
                          checked: allowUnvalidated,
                          onChange: (e) => {
                            allowUnvalidated = e.target.checked;
                            render();
                          },
                        }),
                        'Allow pushing this branch without running a new validation'
                      )
                    : null
                )
              : null,
            el(
              'div',
              { className: 'action-bar' },
              el(
                'div',
                { className: 'action-group' },
                primaryActions.map(makeActionBtn),
                otherActions.map(makeActionBtn)
              ),
              el(
                'div',
                { className: 'action-group action-group-right' },
                el('button', {
                  className: 'ghost',
                  disabled: Boolean(state.activeOp),
                  text: 'Re-check status',
                  onClick: () =>
                    vscode.postMessage({
                      type: 'resume',
                      params: { runId: outcome.runId },
                    }),
                }),
                destructiveActions.map(makeActionBtn)
              )
            )
          )
        : null
    );
  }

  function renderPromoteTab() {
    return el(
      'div',
      null,
      renderPromoteForm(),
      renderProgressStepperCard(),
      renderOutcomeCard('Result', state.activeOutcome, { isPlan: false }),
      state.planOutcome && !state.activeOutcome && !state.activeOp
        ? renderOutcomeCard('Plan Preview', state.planOutcome, { isPlan: true })
        : null,
      renderActivityLogCard()
    );
  }

  function renderRunsTab() {
    return el(
      'div',
      null,
      el(
        'div',
        { className: 'row mb-8' },
        el('h2', { text: 'Local Runs' }),
        el('button', {
          className: 'ghost',
          disabled: state.runsLoading,
          text: state.runsLoading ? 'Loading…' : 'Refresh',
          onClick: () => vscode.postMessage({ type: 'loadRuns' }),
        })
      ),
      state.runsError
        ? el('div', { className: 'card card-err' }, el('div', { className: 'muted', text: state.runsError }))
        : null,
      state.runsLoading && state.runs.length === 0
        ? el('div', { className: 'empty' }, el('span', { className: 'spinner' }), 'Loading runs…')
        : state.runs.length === 0
        ? el('div', { className: 'empty', text: 'No local runs found yet.' })
        : state.runs.map((run) =>
            el(
              'div',
              { className: 'run-item' },
              el(
                'div',
                { className: 'row' },
                el('span', { className: 'run-title', text: run.ticket ? `${run.ticket} → ${run.target || '?'}` : run.id }),
                el('span', {
                  className: run.holdPoint ? 'badge badge-warn' : statusBadgeClass(run.status || run.mode),
                  text: run.holdPoint ? 'held' : run.status || run.mode,
                })
              ),
              el(
                'div',
                { className: 'run-meta' },
                el('span', { className: 'mono', text: run.id }),
                ` · ${run.mode}`,
                run.org ? ` · org: ${run.org}` : '',
                run.phase ? ` · phase: ${run.phase}` : '',
                run.holdPoint ? ` · wait: ${run.holdPoint}` : '',
                run.updatedAt ? ` · ${formatDate(run.updatedAt)}` : ''
              ),
              el(
                'div',
                { className: 'btn-row' },
                run.mode === 'promotion' && !state.activeOp
                  ? el('button', {
                      className: run.holdPoint ? '' : 'secondary',
                      text: run.holdPoint ? 'Resume' : 'Inspect',
                      onClick: () => {
                        activeTab = 'promote';
                        vscode.postMessage({ type: 'resume', params: { runId: run.id } });
                      },
                    })
                  : null,
                run.prUrl && isSafeHttpUrl(run.prUrl)
                  ? el('button', {
                      className: 'ghost',
                      text: 'Open PR',
                      onClick: () => vscode.postMessage({ type: 'openUrl', url: run.prUrl }),
                    })
                  : null
              )
            )
          )
    );
  }

  function renderDoctorTab() {
    return el(
      'div',
      null,
      el(
        'div',
        { className: 'row mb-8' },
        el('h2', { text: 'Prerequisites (Doctor)' }),
        el('button', {
          className: 'ghost',
          disabled: state.doctorLoading,
          text: state.doctorLoading ? 'Checking…' : 'Re-run',
          onClick: () => vscode.postMessage({ type: 'runDoctor' }),
        })
      ),
      state.doctorError
        ? el('div', { className: 'card card-err' }, el('div', { className: 'muted', text: state.doctorError }))
        : null,
      state.doctorLoading && !state.doctor
        ? el('div', { className: 'empty' }, el('span', { className: 'spinner' }), 'Running deploydeck doctor…')
        : state.doctor
        ? el(
            'div',
            { className: state.doctor.blocking ? 'card card-err' : 'card card-ok' },
            state.doctor.checks.map((c) => {
              const icon = c.status === 'OK' ? '✓' : c.status === 'warning' ? '!' : '✗';
              const iconColor =
                c.status === 'OK'
                  ? 'text-ok'
                  : c.status === 'warning'
                  ? 'text-warn'
                  : 'text-err';
              return el(
                'div',
                { className: 'check-row' },
                el('div', { className: `check-icon ${iconColor}`, text: icon }),
                el(
                  'div',
                  { className: 'check-body' },
                  el(
                    'div',
                    { className: 'row' },
                    el('span', { className: 'check-name', text: c.name }),
                    el('span', { className: statusBadgeClass(c.status), text: c.status })
                  ),
                  el('div', { className: 'check-detail', text: c.detail }),
                  c.fixCommand
                    ? el(
                        'div',
                        { className: 'fix-row' },
                        el('code', { className: 'code-block fix-code', text: c.fixCommand }),
                        el('button', {
                          className: 'ghost',
                          text: 'Copy',
                          onClick: () => vscode.postMessage({ type: 'copyText', text: c.fixCommand }),
                        })
                      )
                    : null
                )
              );
            })
          )
        : el('div', { className: 'empty', text: 'Click Re-run to check prerequisites.' })
    );
  }

  function render() {
    if (!root) {
      return;
    }
    root.textContent = '';

    if (state.phase === 'checking') {
      root.appendChild(
        el('div', { className: 'empty' }, el('span', { className: 'spinner' }), 'Checking deploydeck CLI…')
      );
      return;
    }
    if (state.phase === 'missing') {
      root.appendChild(renderMissingScreen());
      return;
    }
    if (state.phase === 'no-workspace') {
      root.appendChild(renderNoWorkspace());
      return;
    }

    root.appendChild(renderHeader());
    if (state.generalError) {
      root.appendChild(el('div', { className: 'card card-err' }, el('div', { className: 'muted', text: state.generalError })));
    }
    root.appendChild(renderTabs());

    if (activeTab === 'promote') {
      root.appendChild(renderPromoteTab());
    } else if (activeTab === 'runs') {
      root.appendChild(renderRunsTab());
    } else {
      root.appendChild(renderDoctorTab());
    }
  }

  window.addEventListener('message', (event) => {
    const msg = event.data;
    if (!msg || typeof msg !== 'object') {
      return;
    }
    if (msg.type === 'state') {
      state = msg.state;
      syncFormFromDiscover(state.discover);
      render();
    } else if (msg.type === 'event') {
      state.events = [...state.events, msg.event].slice(-200);
      render();
      const log = root?.querySelector('.events-log');
      if (log) {
        log.scrollTop = log.scrollHeight;
      }
    } else if (msg.type === 'showInstallModal') {
      state.showInstallInstructions = Boolean(msg.visible);
      render();
    }
  });

  render();
  vscode.postMessage({ type: 'ready' });
})();
