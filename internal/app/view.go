package app

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/malavolta/DeployDeck/internal/config"
	"github.com/malavolta/DeployDeck/internal/git"
	"github.com/malavolta/DeployDeck/internal/github"
	"github.com/malavolta/DeployDeck/internal/prereq"
	"github.com/malavolta/DeployDeck/internal/runs"
	"github.com/malavolta/DeployDeck/internal/salesforce"
)

// View renders the update-notice banner (HU-019) followed by the current
// screen (design's data flow: "View() = m.updateBanner() + m.viewBody()").
// An automatic run adds its pause line and its progress timeline between the
// two; both are empty for a manual run.
func (m Model) View() string {
	if m.helpOpen {
		return m.viewHelp()
	}
	top := m.pauseBanner() + m.progressTimeline()
	if top != "" && m.height > 0 {
		// The body windows its lists to the height those lines leave.
		m.height = max(1, m.height-lines(top))
	}
	return m.updateBanner() + top + m.viewBody()
}

// updateBanner returns the HU-019 non-blocking notice line when a newer
// DeployDeck release was found (m.updateAvailable, set only by
// onUpdateCheckDone's hasUpdate branch), or "" otherwise — so every
// pre-existing View() output is unchanged by default.
func (m Model) updateBanner() string {
	if !m.updateAvailable {
		return ""
	}
	line := fmt.Sprintf("Nueva versión de DeployDeck disponible: %s", m.updateLatest)
	if m.state == StateMainMenu {
		if m.deps.CanUpgrade {
			line += " · pulsa u para actualizar"
		} else if m.deps.ReleasesURL != "" {
			line += " · descárgala en " + m.deps.ReleasesURL
		}
	}
	return line + "\n"
}

// viewBody renders the current screen. Each branch mirrors a pane in
// docs/MOCKUPS_TUI.md; the scope edge is PickVerification (no
// delta/validation/push screens in this slice).
func (m Model) viewBody() string {
	switch m.state {
	case StatePrereqCheck:
		return m.viewPrereq()
	case StateMainMenu:
		return m.viewMainMenu()
	case StateDeltaSourceSelect:
		return m.viewDeltaSourceSelect()
	case StatePackageSelect:
		return m.viewPackageSelect()
	case StateSandboxSelect:
		return m.viewSandboxSelect()
	case StateTicketInput:
		return m.viewTicket()
	case StateSourceConfirm:
		return m.viewSourceConfirm()
	case StateCommitDiscovery:
		return m.screenHeader("Buscando commits") + fmt.Sprintf("\n  Ticket: %s\n  Buscando...\n", m.ticket) + "  " + spinnerView(m.spinnerFrame) + "\n" + m.footerLine()
	case StateCommitSelection:
		return m.viewSelection()
	case StateTargetSelection:
		return m.viewTarget()
	case StatePlanPreview:
		return m.viewPlanPreview()
	case StateBranchCreation:
		return m.screenHeader("Creando rama de promoción") + fmt.Sprintf("\n  %s\n", m.branchName) + "  " + spinnerView(m.spinnerFrame) + "\n" + m.footerLine()
	case StateCherryPicking:
		return m.viewCherryPicking()
	case StateCherryPickConflict:
		return m.viewConflict()
	case StateAborted:
		return m.screenHeader("Cherry-pick abortado") + "\n  El run fue abortado. No se genera delta ni validación.\n" + m.abortedTail()
	case StatePickVerification:
		return m.viewVerification()
	case StateDeltaGeneration:
		return m.viewDeltaGeneration()
	case StatePackageReview:
		return m.viewPackageReview()
	case StateCodeAnalyzer:
		return m.viewCodeAnalyzer()
	case StateProfileGuard:
		return m.viewProfileGuard()
	case StateQueueReview:
		return m.viewQueueReview()
	case StateValidationStart:
		return m.viewValidationStart()
	case StateValidationPolling:
		return m.viewValidationPolling()
	case StateCancelConfirm:
		return m.viewCancelConfirm()
	case StateRunHistory:
		return m.viewRunHistory()
	case StateRunDetail:
		return m.viewRunDetail()
	case StateQuickDeploy:
		return m.viewQuickDeploy()
	case StatePushPreparation:
		return m.viewPushPreparation()
	case StateBranchCleanup:
		return m.viewBranchCleanup()
	case StateBranchCollision:
		return m.viewBranchCollision()
	case StateDeployGateBlocked:
		return m.viewDeployGateBlocked()
	case StateSucceeded, StateFailed, StateCanceled:
		return m.viewValidationResult()
	case StateError:
		return m.screenHeader("Error") + fmt.Sprintf("\n  %v\n", m.err) + m.footerLine()
	}
	return ""
}

func header(title string) string {
	return "DeployDeck > " + styleBold.Render(title) + "\n"
}

// contextBar renders the persistent "repo · branch [· org]" line every
// screen shows (design D2, "Persistent Context Bar" requirement): the org
// segment is appended only once m.plan.SandboxAlias is resolved
// (omit-until-resolved — never a dangling placeholder for an unresolved
// org). branch is m.originalBranch, captured asynchronously at startup
// (originalBranchCmd) — "" until it lands, rendering as a bare trailing
// separator rather than blocking the bar.
func (m Model) contextBar() string {
	line := "  " + filepath.Base(m.deps.GitRoot) + " · " + m.originalBranch
	if m.plan.SandboxAlias != "" {
		line += " · " + m.plan.SandboxAlias
	}
	return line + "\n"
}

// screenHeader composes a screen's title line with the persistent context
// bar (design's Data Flow: "screenHeader = header(title) + m.contextBar()"),
// the single seam every screen routes through so the bar is never
// per-screen-optional.
func (m Model) screenHeader(title string) string {
	return header(title) + m.contextBar()
}

// noticeLine renders the transient notice (empty when there is none); used by
// the screens that gained notices in this change (ADR-7).
func (m Model) noticeLine() string {
	if m.notice == "" {
		return ""
	}
	return "\n  " + styleWarn.Render(m.notice) + "\n"
}

// abortedTail is the Aborted screen's notice and footer, replaced by the
// inline delete confirmation while one is active.
func (m Model) abortedTail() string {
	if v, ok := m.deleteConfirmView(); ok {
		return v
	}
	return m.noticeLine() + m.footerLine()
}

func footer(text string) string {
	return "\n[ " + text + " ]\n"
}

// spinnerFrames are the animated progress-spinner glyphs (design D5), cycled
// by spinnerView. Frame 0 ("|") is deterministic so a fresh screen entry
// always renders the same first frame.
var spinnerFrames = [4]rune{'|', '/', '-', '\\'}

// spinnerView renders the spinner glyph for frame f, cycling through
// spinnerFrames. It is always appended AFTER a screen's existing static
// text — never replacing any asserted substring (design's Open Question:
// "Spinner char must not be captured by any in-progress-screen Contains").
func spinnerView(f int) string {
	return string(spinnerFrames[f%len(spinnerFrames)])
}

func (m Model) viewPrereq() string {
	var b strings.Builder
	b.WriteString(m.screenHeader("Doctor"))
	// Required: Deps.Dir is unset in production (design.md ADR-3 — main
	// wires the three named roots and leaves Dir as the zero-value
	// compatibility base). No dedicated test for this one line (budget
	// lever 1) — contextBar's test above already proves GitRoot is read
	// correctly from a nested Deps.
	b.WriteString(fmt.Sprintf("\n  Repo: %s\n\n  Prerequisitos\n\n", m.deps.GitRoot))
	if len(m.checks) == 0 {
		b.WriteString("  " + spinnerView(m.spinnerFrame) + " Comprobando prerequisitos…\n")
	}
	for _, c := range m.checks {
		b.WriteString(fmt.Sprintf("  %s %s  %s\n", mark(statusMark(c.Status)), c.Name, c.Detail))
		if c.FixCommand != "" {
			b.WriteString("      fix: " + c.FixCommand + "\n")
		}
	}
	if m.pluginInstalling {
		b.WriteString("\n  " + spinnerView(m.spinnerFrame) + " Instalando plugin code-analyzer de sf…\n")
	} else if m.pluginInstallConfirm {
		b.WriteString("\n  ¿Instalar el plugin code-analyzer de sf (sf plugins install code-analyzer)?\n")
	} else if m.pluginInstallErr != nil {
		b.WriteString(fmt.Sprintf("\n  %s Error instalando code-analyzer: %v\n", mark("XX"), m.pluginInstallErr))
	}
	if m.notice != "" {
		b.WriteString("\n  " + m.notice + "\n")
	}
	b.WriteString(m.footerLine())
	return b.String()
}

func statusMark(s prereq.Status) string {
	switch s {
	case prereq.StatusOK:
		return "OK"
	case prereq.StatusWarning:
		return "!!"
	case prereq.StatusBlocking:
		return "XX"
	default:
		return "--"
	}
}

// viewMainMenu renders HU-018's StateMainMenu (design ADR-1): the three
// implemented mode entries (hide-unimplemented via visibleMenuEntries) with the
// selected row marked, over a quit footer. The cursor indexes the SAME filtered
// slice keyMainMenu navigates, so the marker and the selectable set never
// diverge.
func (m Model) viewMainMenu() string {
	var b strings.Builder
	b.WriteString(m.screenHeader("Menú Principal"))
	b.WriteString("\n  ¿Qué quieres hacer?\n\n")
	for i, e := range visibleMenuEntries(menuEntries) {
		cursor := " "
		if i == m.menuCursor {
			cursor = ">"
		}
		b.WriteString(fmt.Sprintf("  %s %s\n", cursor, e.label))
		if e.description != "" {
			b.WriteString("      " + e.description + "\n")
		}
	}
	if m.notice != "" {
		b.WriteString("\n  " + m.notice + "\n")
	}
	b.WriteString(m.footerLine())
	return b.String()
}

// viewDeltaSourceSelect renders HU-018's standalone-delta base-branch picker
// (Group 3): the current ref (always HEAD — deltaCmd hardcodes "to",
// display-only), the branch list loaded by standaloneBranchesCmd with the
// cursor marker, over a back/quit footer.
func (m Model) viewDeltaSourceSelect() string {
	var b strings.Builder
	if m.standaloneMode == "review" {
		b.WriteString(m.screenHeader("Revisar Rama"))
		b.WriteString("\n  Ref actual: HEAD\n\n  Selecciona la rama base contra la que analizar HEAD:\n\n")
	} else {
		b.WriteString(m.screenHeader("Generar Delta Package"))
		b.WriteString("\n  Ref actual: HEAD\n\n  Rama base\n\n")
	}
	if len(m.branchList) == 0 {
		b.WriteString("  Cargando ramas...\n")
	}
	for i, br := range m.branchList {
		cursor := " "
		if i == m.branchCursor {
			cursor = ">"
		}
		b.WriteString(fmt.Sprintf("  %s %s\n", cursor, br.Name))
	}
	if m.notice != "" {
		b.WriteString("\n  " + m.notice + "\n")
	}
	b.WriteString(m.footerLine())
	return b.String()
}

// viewPackageSelect renders HU-018's standalone-validation package-path
// input (StatePackageSelect, Group 4): the typed path, echoed the same way
// viewTicket echoes its buffer, plus an actionable notice on a pre-check
// failure (confirmPackageSelect: parsePackageFile is checked BEFORE launch,
// never after), over a back footer.
func (m Model) viewPackageSelect() string {
	var b strings.Builder
	b.WriteString(m.screenHeader("Validar Package"))
	b.WriteString("\n  Ruta al package.xml\n\n")
	b.WriteString("  " + m.packagePath + "_\n")
	if m.notice != "" {
		b.WriteString("\n  " + m.notice + "\n")
	}
	b.WriteString(m.footerLine())
	return b.String()
}

// viewSandboxSelect renders HU-018's standalone-validation sandbox picker
// (StateSandboxSelect, Group 4): the chosen package path, the configured
// sandbox aliases (standaloneSandboxAliases) with the cursor marker, over a
// back-one-step footer. Confirming here pre-creates the Mode="validate" run
// and fires validateCmd (confirmSandboxSelect).
func (m Model) viewSandboxSelect() string {
	var b strings.Builder
	b.WriteString(m.screenHeader("Elegir Sandbox"))
	b.WriteString(fmt.Sprintf("\n  Package: %s\n\n  Sandbox\n\n", m.packagePath))
	if len(m.sandboxList) == 0 {
		b.WriteString("  (sin sandboxes configuradas)\n")
	}
	for i, alias := range m.sandboxList {
		cursor := " "
		if i == m.sandboxCursor {
			cursor = ">"
		}
		b.WriteString(fmt.Sprintf("  %s %s\n", cursor, alias))
	}
	if m.notice != "" {
		b.WriteString("\n  " + m.notice + "\n")
	}
	b.WriteString(m.footerLine())
	return b.String()
}

func (m Model) viewTicket() string {
	var b strings.Builder
	b.WriteString(m.screenHeader("Promocionar Commits"))
	b.WriteString("\n  Ticket o incidencia\n\n")
	b.WriteString("  " + m.ticket + "_\n")
	if m.ticketFromBranch && m.ticket != "" {
		b.WriteString("\n  (sugerido desde la rama actual)\n")
	}
	if len(m.deps.Config.TicketPatterns) > 0 {
		b.WriteString("\n  Patrones configurados:\n")
		for _, p := range m.deps.Config.TicketPatterns {
			b.WriteString("  - " + p + "\n")
		}
	}
	b.WriteString("\n  Tambien se buscaran ramas que contengan el texto introducido.\n")
	if m.notice != "" {
		b.WriteString("\n  " + m.notice + "\n")
	}
	b.WriteString(m.footerLine())
	return b.String()
}

// viewSourceConfirm renders the pending m.source.Name confirm prompt.
func (m Model) viewSourceConfirm() string {
	var b strings.Builder
	b.WriteString(m.screenHeader("Confirmar Rama Origen"))
	b.WriteString(fmt.Sprintf("\n  ¿Usar la rama actual '%s' como origen? [s/N]\n", m.source.Name))
	b.WriteString(m.footerLine())
	return b.String()
}

func (m Model) viewSelection() string {
	var b strings.Builder
	b.WriteString(m.screenHeader("Commits Encontrados"))
	b.WriteString(fmt.Sprintf("\n  Ticket: %s\n", m.ticket))
	if m.source.Name != "" {
		// "Rama origen" is the unified glossary term for the discovered source
		// branch (spec: "Source-Branch Terminology Is Consistent"), matching
		// viewSourceConfirm's own "Confirmar Rama Origen" title/prompt — the
		// reference phrasing (design D4).
		b.WriteString(fmt.Sprintf("  Rama origen: %s\n", m.source.Name))
	}
	if m.prelim != "" {
		b.WriteString(fmt.Sprintf("  Destino preliminar: %s\n", m.prelim))
	}
	b.WriteString("\n")

	if len(m.items) == 0 {
		b.WriteString("  No se encontraron commits en el rango.\n")
		for _, alt := range m.discovery.Alternatives {
			b.WriteString("  - " + alt + "\n")
		}
	}

	var rows []string
	for i, it := range m.items {
		cursor := " "
		if i == m.cursor {
			cursor = ">"
		}
		selMark := selectionMark(it)
		line := fmt.Sprintf("%s %s %s  %s  %s  %s", cursor, mark(selMark), it.ShortSHA, it.Date.Format("2006-01-02"), it.Author, it.Subject)
		if it.Disabled {
			line += "  [" + it.Reason + "]"
		}
		rows = append(rows, line)
	}
	var tail strings.Builder
	tail.WriteString(fmt.Sprintf("\n  Seleccionados: %d\n", countSelected(m.items)))
	if warnings := m.selectionWarnings(); len(warnings) > 0 {
		tail.WriteString("\n  Advertencias:\n")
		for _, w := range warnings {
			tail.WriteString("  - " + w + "\n")
		}
	}
	if m.notice != "" {
		tail.WriteString("\n  " + m.notice + "\n")
	}
	tail.WriteString(m.footerLine())
	b.WriteString(m.windowedRows(b.String(), tail.String(), rows, m.cursor))
	b.WriteString(tail.String())
	return b.String()
}

func selectionMark(it git.CommitSelectionItem) string {
	switch {
	case it.Disabled && it.Merge:
		return "-"
	case it.Disabled:
		return "!"
	case it.Selected:
		return "x"
	default:
		return " "
	}
}

func countSelected(items []git.CommitSelectionItem) int {
	n := 0
	for _, it := range items {
		if it.Selected {
			n++
		}
	}
	return n
}

// selectionWarnings assembles the re-promote missing-commit warning, the
// per-file dependency warnings, and multi-ticket notices shown on the
// selection screen. The re-promote warning is prepended so a prior-run
// commit with no patch-id equivalent in the new range is never silently
// omitted (re-promotion spec: "Missing Commit Warned Explicitly").
func (m Model) selectionWarnings() []string {
	var out []string
	if len(m.rePromoteMissing) > 0 {
		out = append(out, fmt.Sprintf(
			"re-promoción: %d commit(s) del run anterior no tienen equivalente en el nuevo rango: %s",
			len(m.rePromoteMissing), strings.Join(m.rePromoteMissing, ", "),
		))
	}
	for _, w := range m.depWarnings {
		out = append(out, fmt.Sprintf("%s tiene 1 commit intermedio no seleccionado (%s)", w.File, w.UnselectedSHA))
	}
	for _, it := range m.items {
		if it.MultiTicketNotice {
			out = append(out, fmt.Sprintf("%s menciona también %s", it.ShortSHA, strings.Join(it.OtherTickets, ", ")))
		}
	}
	return out
}

func (m Model) viewTarget() string {
	var b strings.Builder
	b.WriteString(m.screenHeader("Seleccionar Destino"))
	b.WriteString(fmt.Sprintf("\n  Ticket: %s\n  Commits seleccionados: %d\n\n  Rama destino\n", m.plan.Ticket, len(m.plan.SelectedCommits)))
	for i, d := range m.destinations {
		cursor := " "
		if i == m.targetCursor {
			cursor = ">"
		}
		line := fmt.Sprintf("%s %-14s Sandbox: %s", cursor, d.Branch, d.Sandbox.Alias)
		if !d.SandboxResolved {
			line += "  [sin sandbox]"
		}
		if git.IsProductionBranch(d.Branch) {
			line += "  [protegida]"
		}
		b.WriteString(line + "\n")
	}
	if m.notice != "" {
		b.WriteString("\n  " + m.notice + "\n")
	}
	b.WriteString(m.footerLine())
	return b.String()
}

func (m Model) viewPlanPreview() string {
	var b strings.Builder
	b.WriteString(m.screenHeader("Preview Del Plan"))
	b.WriteString(fmt.Sprintf("\n  Ticket:          %s\n", m.plan.Ticket))
	b.WriteString(fmt.Sprintf("  Target branch:   %s\n", m.plan.TargetBranch))
	b.WriteString(fmt.Sprintf("  Target org:      %s\n", m.plan.SandboxAlias))
	b.WriteString(fmt.Sprintf("  Deploy branch:   %s\n", m.branchName))
	if m.sandboxWarn {
		b.WriteString(fmt.Sprintf("\n  Warning: la sandbox %s no está autenticada.\n", m.plan.SandboxAlias))
	}
	b.WriteString("\n  Commits a aplicar:\n")
	for i, c := range m.plan.SelectedCommits {
		b.WriteString(fmt.Sprintf("  %d. %s  %s\n", i+1, c.ShortSHA, c.Subject))
	}
	b.WriteString("\n  Comandos previstos:\n")
	b.WriteString("  git fetch origin\n")
	b.WriteString(fmt.Sprintf("  git checkout -b %s origin/%s\n", m.branchName, m.plan.TargetBranch))
	for _, c := range m.plan.SelectedCommits {
		// "-x" mirrors the executed command (git.cherryPickArgs, design D4's
		// provenance trailer) so the preview never shows a stale command
		// shape — "shown == executed".
		b.WriteString("  git cherry-pick -x " + c.ShortSHA + "\n")
	}
	b.WriteString(m.planConsent())
	b.WriteString(m.footerLine())
	return b.String()
}

func (m Model) viewCherryPicking() string {
	var b strings.Builder
	b.WriteString(m.screenHeader("Aplicando Cherry-Picks"))
	b.WriteString(fmt.Sprintf("\n  Rama: %s\n  Base: origin/%s\n\n", m.branchName, m.plan.TargetBranch))
	for _, c := range m.plan.SelectedCommits {
		b.WriteString(fmt.Sprintf("  [..] %s %s\n", c.ShortSHA, c.Subject))
	}
	b.WriteString("  " + spinnerView(m.spinnerFrame) + "\n")
	b.WriteString(m.footerLine())
	return b.String()
}

func (m Model) viewConflict() string {
	var b strings.Builder
	b.WriteString(m.screenHeader("Conflicto De Cherry-Pick"))
	b.WriteString("\n")
	// Ticket + "pick N of M" render identically for a fresh sequence and a
	// resumed one (cherry-pick spec: rehydrated conflict context, HU-013 AC
	// docs/HISTORIAS.md:846). pickTotal is 0 outside a cherry-pick, so the
	// counter is omitted then.
	if m.plan.Ticket != "" {
		b.WriteString(fmt.Sprintf("  Ticket: %s\n", m.plan.Ticket))
	}
	if m.pickTotal > 0 {
		b.WriteString(fmt.Sprintf("  Pick %d de %d\n", m.pickIndex, m.pickTotal))
	}
	if m.repoState.CurrentSHA != "" {
		b.WriteString(fmt.Sprintf("  Commit actual: %s\n", m.repoState.CurrentSHA))
	}
	b.WriteString("\n  Archivos en conflicto (se actualiza solo al detectar cambios en el repo):\n\n")
	for i, f := range m.repoState.Unmerged {
		sel := " "
		if i == m.conflictCursor() {
			sel = ">"
		}
		b.WriteString(fmt.Sprintf("  %s %s %s\n", sel, mark(conflictMark(f.Kind)), f.Path))
	}
	if m.continueEnabled {
		b.WriteString("\n  Continuar: habilitado\n")
	} else {
		b.WriteString("\n  Continuar: deshabilitado")
		if len(m.continuePending) > 0 {
			b.WriteString(" (" + strings.Join(m.continuePending, "; ") + ")")
		}
		b.WriteString("\n")
	}
	if m.notice != "" {
		b.WriteString("\n  " + m.notice + "\n")
	}
	b.WriteString(m.footerLine())
	return b.String()
}

func conflictMark(k git.ConflictKind) string {
	switch k {
	case git.ConflictModifyDelete:
		return "D"
	case git.ConflictBinary:
		return "B"
	default:
		return "U"
	}
}

func (m Model) viewDeltaGeneration() string {
	var b strings.Builder
	b.WriteString(m.screenHeader("Generando Delta"))
	if m.deltaErr != nil {
		b.WriteString("\n  " + mark("XX") + " sfdx-git-delta falló. No se ejecuta validación.\n\n")
		b.WriteString("  Salida:\n")
		b.WriteString("  " + m.deltaErr.Error() + "\n")
		b.WriteString(m.footerLine())
		return b.String()
	}
	b.WriteString(fmt.Sprintf("\n  Comparando origin/%s..HEAD\n  Generando package.xml...\n", m.plan.TargetBranch))
	b.WriteString("  " + spinnerView(m.spinnerFrame) + "\n")
	b.WriteString(m.footerLine())
	return b.String()
}

func (m Model) packageReviewLines() []string {
	lines := []string{"", "  Cambios aditivos (package.xml):"}
	if len(m.summary.Types) == 0 {
		lines = append(lines, "  (sin tipos)")
	}
	for _, t := range m.summary.Types {
		lines = append(lines, fmt.Sprintf("  - %-16s %d", t.Name, t.Count))
	}

	if m.summary.HasDestructive {
		lines = append(lines, "", "  "+mark("!!")+" Cambios destructivos (destructiveChanges.xml):")
		for _, t := range m.summary.DestructiveTypes {
			lines = append(lines, fmt.Sprintf("  - %-16s %d", t.Name, t.Count))
		}
	}

	if len(m.summary.SensitiveTypes) > 0 {
		lines = append(lines, "", "  "+mark("!!")+" Metadata sensible: "+strings.Join(m.summary.SensitiveTypes, ", "))
	}

	if len(m.summary.OutsideSourceDirs) > 0 {
		lines = append(lines, "", "  Ficheros fuera de sourceDirs configurados:")
		for _, f := range m.summary.OutsideSourceDirs {
			lines = append(lines, "  - "+f)
		}
	}

	if m.summary.Empty {
		if m.emptyConfirmed {
			lines = append(lines, "", "  "+mark("!!")+" Package vacío: override confirmado.")
		} else {
			lines = append(lines, "", "  "+mark("!!")+" Package vacío. Validación bloqueada hasta confirmar override.")
		}
	}

	if m.notice != "" {
		lines = append(lines, "", "  "+m.notice)
	}
	return lines
}

func (m Model) packageReviewChrome() string {
	return m.updateBanner() + m.screenHeader("Resumen De Package") + "\n"
}

func (m Model) packageReviewRows() int {
	return listRows(m.height, m.packageReviewChrome())
}

func (m Model) packageReviewScrollable() bool {
	rows := m.packageReviewRows()
	return rows > 0 && len(m.packageReviewLines()) > rows
}

func (m Model) viewPackageReview() string {
	var b strings.Builder
	b.WriteString(m.screenHeader("Resumen De Package"))
	content := m.packageReviewLines()
	start, end := scrollWindow(m.packageScroll, len(content), m.packageReviewRows())
	b.WriteString(overflow(start, true))
	for _, l := range content[start:end] {
		b.WriteString(truncate(l, m.width) + "\n")
	}
	b.WriteString(overflow(len(content)-end, false))
	// HU-018 standalone delta: enter/e are neutralized, so bindings() drops them.
	b.WriteString(m.footerLine())
	return b.String()
}

// viewQueueReview renders HU-009's deploy-queue screen (mockup
// docs/MOCKUPS_TUI.md "Cola De Deploys"): each active job's user, status,
// elapsed time, and component/test progress, highlighting the current run's
// own job (when present) with its approximate 1-based position in the
// CreatedDate-ordered list.
func (m Model) codeAnalyzerLines() []string {
	lines := []string{""}
	switch {
	case m.analyzerLoading:
		lines = append(lines, "  "+spinnerView(m.spinnerFrame)+" Ejecutando Salesforce Code Analyzer (destino vs. origen)…")
	case m.analyzerErr != nil:
		lines = append(lines, fmt.Sprintf("  %s Error al ejecutar Code Analyzer: %v", mark("XX"), m.analyzerErr))
		lines = append(lines, "", "  Pulsa r para reintentar o Esc para volver.")
	case m.analyzerResult.Passed:
		lines = append(lines, fmt.Sprintf("  %s Code Analyzer sin nuevas violaciones (%d archivo(s) analizados)", mark("OK"), m.analyzerResult.AffectedFiles))
		if len(m.analyzerResult.Increased) > 0 {
			lines = append(lines, fmt.Sprintf("  %s failOnIncrease=false: %d regla(s) con aumento informativo", mark("!!"), len(m.analyzerResult.Increased)))
		}
	default:
		lines = append(lines, fmt.Sprintf("  %s Se detectaron nuevas violaciones (bloqueado hasta corregir)", mark("XX")))
		lines = append(lines, fmt.Sprintf("  Archivos analizados: %d (en destino: %d)", m.analyzerResult.AffectedFiles, m.analyzerResult.TargetScannedFiles))
		lines = append(lines, "", "  Resumen por archivo y regla (antes → ahora):")
		for _, d := range m.analyzerResult.Increased {
			lines = append(lines, fmt.Sprintf("    %s · %s (%s): %d → %d (+%d)", d.File, d.Rule, d.Engine, d.Before, d.After, d.Delta))
		}
		if len(m.analyzerResult.NewViolations) > 0 {
			lines = append(lines, "", "  Detalle de violaciones:")
			for _, v := range m.analyzerResult.NewViolations {
				lines = append(lines, fmt.Sprintf("    %s:%d · [sev %d] %s · %s", v.File, v.Line, v.Severity, v.Rule, v.Message))
			}
		}
		lines = append(lines, "", "  Corrige las violaciones en la rama de promoción y pulsa r para volver a analizar.")
	}
	if m.notice != "" {
		lines = append(lines, "", "  "+m.notice)
	}
	return lines
}

func (m Model) codeAnalyzerChrome() string {
	return m.updateBanner() + m.screenHeader("Code Analyzer") + "\n"
}

func (m Model) codeAnalyzerRows() int {
	return listRows(m.height, m.codeAnalyzerChrome())
}

func (m Model) codeAnalyzerScrollable() bool {
	rows := m.codeAnalyzerRows()
	return rows > 0 && len(m.codeAnalyzerLines()) > rows
}

func (m Model) viewCodeAnalyzer() string {
	var b strings.Builder
	b.WriteString(m.screenHeader("Code Analyzer"))
	content := m.codeAnalyzerLines()
	start, end := scrollWindow(m.analyzerScroll, len(content), m.codeAnalyzerRows())
	b.WriteString(overflow(start, true))
	for _, l := range content[start:end] {
		b.WriteString(truncate(l, m.width) + "\n")
	}
	b.WriteString(overflow(len(content)-end, false))
	b.WriteString(m.footerLine())
	return b.String()
}

func (m Model) profileGuardLines() []string {
	lines := []string{""}
	switch {
	case m.profileGuardLoading:
		lines = append(lines, "  "+spinnerView(m.spinnerFrame)+" Verificando permisos en perfiles (*.profile-meta.xml)…")
	case m.profileGuardErr != nil:
		lines = append(lines, fmt.Sprintf("  %s No se pudieron analizar los perfiles: %v", mark("!!"), m.profileGuardErr))
		lines = append(lines, "", "  Pulsa Enter para continuar de todas formas, r para reintentar o Esc para volver.")
	case !m.profileGuardResult.HasChanges():
		lines = append(lines, fmt.Sprintf("  %s Sin cambios de permisos en perfiles (%d perfil(es) revisados)", mark("OK"), m.profileGuardResult.ProfilesScanned))
	default:
		lines = append(lines, fmt.Sprintf("  %s Advertencia: se detectaron cambios de permisos en perfiles (%d perfil(es) revisados)", mark("!!"), m.profileGuardResult.ProfilesScanned))
		lines = append(lines, "", "  Cambios detectados:")
		for _, ch := range m.profileGuardResult.Changes {
			lines = append(lines, fmt.Sprintf("    %s · %s · %s: %s (%s)", ch.File, ch.Category, ch.Name, ch.Kind, ch.Detail))
		}
		lines = append(lines, "", "  Pulsa Enter para continuar de todas formas, r para re-analizar o Esc para volver.")
	}
	if m.notice != "" {
		lines = append(lines, "", "  "+m.notice)
	}
	return lines
}

func (m Model) profileGuardChrome() string {
	return m.updateBanner() + m.screenHeader("Permisos en Perfiles") + "\n"
}

func (m Model) profileGuardRows() int {
	return listRows(m.height, m.profileGuardChrome())
}

func (m Model) profileGuardScrollable() bool {
	rows := m.profileGuardRows()
	return rows > 0 && len(m.profileGuardLines()) > rows
}

func (m Model) viewProfileGuard() string {
	var b strings.Builder
	b.WriteString(m.screenHeader("Permisos en Perfiles"))
	content := m.profileGuardLines()
	start, end := scrollWindow(m.profileGuardScroll, len(content), m.profileGuardRows())
	b.WriteString(overflow(start, true))
	for _, l := range content[start:end] {
		b.WriteString(truncate(l, m.width) + "\n")
	}
	b.WriteString(overflow(len(content)-end, false))
	b.WriteString(m.footerLine())
	return b.String()
}

func (m Model) viewQueueReview() string {
	var b strings.Builder
	b.WriteString(m.screenHeader("Cola De Deploys: " + m.plan.SandboxAlias))

	if m.queueErr != nil {
		b.WriteString("\n  " + mark("XX") + " No se pudo consultar la cola de despliegues (el flujo sigue vivo):\n\n")
		b.WriteString("  " + m.queueErr.Error() + "\n")
		b.WriteString(m.footerLine())
		return b.String()
	}

	b.WriteString("\n  Jobs activos\n\n")
	if m.queueLoading {
		b.WriteString("  " + spinnerView(m.spinnerFrame) + "\n")
	}
	if len(m.queue) == 0 {
		b.WriteString("  (sin jobs en cola)\n")
	} else {
		// Column header row (spec: "Labeled Table Column Headers"), aligned to
		// the SAME width specifiers as the data row directly below.
		b.WriteString(fmt.Sprintf("  %-3s %-10s %-12s %-10s %-16s %4s  %-11s %s\n",
			"#", "Job Id", "Estado", "Tipo", "Creado por", "Tiempo", "Componentes", "Tests"))
	}
	ownPosition := 0
	for i, e := range m.queue {
		ownMark := ""
		if m.identity != "" && e.Username == m.identity {
			ownMark = "  [propio]"
			ownPosition = i + 1
		}
		kind := "Despliegue"
		if e.CheckOnly {
			kind = "Validación"
		}
		b.WriteString(fmt.Sprintf("  %d. %-10s %-12s %-10s %-16s %4s  Componentes %d/%d  Tests %d/%d%s\n",
			i+1, e.JobID, e.Status, kind, sanitizeTermLine(e.CreatedBy), m.queueElapsed(e),
			e.Components.Deployed, e.Components.Total,
			e.Tests.Completed, e.Tests.Total, ownMark))
		// D8 (deploy-error-detail): an errored entry (ErrorMessage or
		// ErrorStatusCode non-empty) shows that detail in red, with a
		// non-empty StateDetail rendered as context. A non-errored entry
		// renders NO extra line — progress-only StateDetail display stays
		// out of scope (design.md Open Questions).
		if e.ErrorMessage != "" || e.ErrorStatusCode != "" {
			// Remediation (risk WARNING): sanitize the org-sourced fields
			// FIRST — another org member's ErrorMessage/ErrorStatusCode/
			// StateDetail must not be able to inject ANSI escapes or a fake
			// queue row via an embedded newline — THEN compose the detail
			// string (composes with the reliability fix below: format after
			// sanitizing, never before).
			code := sanitizeTermLine(e.ErrorStatusCode)
			message := sanitizeTermLine(e.ErrorMessage)
			line := "     " + mark("XX") + " " + queueErrorDetail(code, message)
			if e.StateDetail != "" {
				line += fmt.Sprintf(" [%s]", sanitizeTermLine(e.StateDetail))
			}
			b.WriteString(line + "\n")
		}
	}
	if ownPosition > 0 {
		b.WriteString(fmt.Sprintf("\n  Posición aproximada de tu job: %d\n", ownPosition))
	}

	if m.notice != "" {
		b.WriteString("\n  " + m.notice + "\n")
	}
	b.WriteString(m.footerLine())
	return b.String()
}

// queueElapsed renders the elapsed time since a queue entry started
// (StartDate, falling back to CreatedDate for a job not yet started),
// relative to the model's injected clock. A zero timestamp (unparseable or
// missing) renders as "-" rather than a nonsensical duration.
func (m Model) queueElapsed(e salesforce.DeployQueueEntry) string {
	start := e.StartDate
	if start.IsZero() {
		start = e.CreatedDate
	}
	if start.IsZero() {
		return "-"
	}
	elapsed := m.now().Sub(start)
	if elapsed < 0 {
		elapsed = 0
	}
	return fmt.Sprintf("%dm", int(elapsed.Minutes()))
}

// queueErrorDetail composes a queue entry's error line from its (already
// sanitized) status code and message without a dangling separator
// (reliability bug fix): both present join as "(CODE) message"; either
// alone renders bare — never "(CODE) " with a trailing space when the
// message is empty.
func queueErrorDetail(code, message string) string {
	switch {
	case code != "" && message != "":
		return fmt.Sprintf("(%s) %s", code, message)
	case code != "":
		return fmt.Sprintf("(%s)", code)
	default:
		return message
	}
}

func (m Model) viewValidationStart() string {
	var b strings.Builder
	b.WriteString(m.screenHeader("Lanzando Validación"))
	if m.validateErr != nil {
		b.WriteString("\n  " + mark("XX") + " Salesforce CLI devolvió error (el flujo sigue vivo):\n\n")
		b.WriteString("  " + m.validateErr.Error() + "\n")
		// D7: surface the persisted validate.json companion's path (when
		// persistence succeeded), so the raw envelope stays reachable.
		if m.validateRawPath != "" {
			b.WriteString("\n  " + styleDim.Render("Detalle completo: "+m.validateRawPath) + "\n")
		}
		b.WriteString(m.footerLine())
		return b.String()
	}
	b.WriteString(fmt.Sprintf("\n  Target org: %s\n  Test level: %s\n  Validando (async)...\n", m.plan.SandboxAlias, m.plan.TestLevel))
	b.WriteString("  " + spinnerView(m.spinnerFrame) + "\n")
	b.WriteString(m.footerLine())
	return b.String()
}

func (m Model) viewValidationPolling() string {
	var b strings.Builder
	b.WriteString(m.screenHeader("Validación En Vivo"))
	b.WriteString(m.validationBody())
	b.WriteString(m.pollingClock())
	if m.reportErr != nil {
		b.WriteString("\n  (error transitorio, reintentando: " + m.reportErr.Error() + ")\n")
	}
	b.WriteString(m.footerLine())
	return b.String()
}

// pollingClock is the live elapsed / last-poll line, derived from the injected
// clock at render time (the spinner tick refreshes it; no extra polling).
func (m Model) pollingClock() string {
	last := "pendiente"
	if !m.lastReportAt.IsZero() {
		last = fmt.Sprintf("hace %ds", int(max(m.now().Sub(m.lastReportAt), 0)/time.Second))
	}
	return fmt.Sprintf("  Transcurrido: %s · Último sondeo: %s\n", clock(m.now().Sub(m.pollStart)), last)
}

// viewCancelConfirm renders HU-012's typed-confirmation cancel screen (mockup
// docs/MOCKUPS_TUI.md "Confirmacion De Cancelacion"): it shows the current
// run's OWN job id/org/status and echoes the CANCELAR prompt with what the user
// has typed so far. Confirm only fires when the typed text exactly equals
// CANCELAR (keyCancelConfirm). A cancel failure is surfaced here (non-terminal,
// the run stays unmarked) so the user can retry or back out.
func (m Model) viewCancelConfirm() string {
	var b strings.Builder
	b.WriteString(m.screenHeader("Cancelar Validación"))
	b.WriteString("\n  Vas a cancelar tu job:\n\n")
	b.WriteString(fmt.Sprintf("  Job Id: %s\n", m.jobID))
	b.WriteString(fmt.Sprintf("  Org:    %s\n", m.plan.SandboxAlias))
	b.WriteString(fmt.Sprintf("  Estado: %s\n", m.report.Status))
	b.WriteString("\n  Esta acción no afecta jobs de otros usuarios.\n")
	b.WriteString("\n  Escribe CANCELAR para confirmar:\n")
	b.WriteString("  " + m.cancelInput + "_\n")
	if m.cancelErr != nil {
		b.WriteString("\n  " + mark("XX") + " La cancelación falló (el run NO se marca como cancelado):\n")
		b.WriteString("  " + m.cancelErr.Error() + "\n")
	}
	if m.notice != "" {
		b.WriteString("\n  " + m.notice + "\n")
	}
	b.WriteString(m.footerLine())
	return b.String()
}

// viewQuickDeploy renders HU-015's quick-deploy screen (quick-deploy spec:
// "Suggested Command Displayed, Not Executed By Default"): it ALWAYS shows
// the suggested `sf project deploy quick` command for the SELECTED ROW's own
// JobID/target-org alias, regardless of whether execution is currently
// gated on. When quickDeployExecAllowed is false for this row (AllowExecution
// off, or a blocked production target), a note explains the screen is
// suggest-only for the current configuration — the command above is shown
// but never run. Otherwise it echoes the typed DESPLEGAR confirmation
// prompt. A failed quick deploy surfaces its error (m.quickErr, the run left
// unmarked, mirroring viewCancelConfirm's cancelErr display).
func (m Model) viewQuickDeploy() string {
	var b strings.Builder
	b.WriteString(m.screenHeader("Quick Deploy"))

	if m.runsCursor < 0 || m.runsCursor >= len(m.runs) {
		b.WriteString("\n  (sin run seleccionado)\n")
		b.WriteString(m.footerLine())
		return b.String()
	}
	rec := m.runs[m.runsCursor]
	isProd := git.IsProductionTarget(m.deps.Config, rec.Target)
	allowed := quickDeployExecAllowed(m.deps.Config, isProd)

	b.WriteString(fmt.Sprintf("\n  Job Id: %s\n", rec.JobID))
	b.WriteString(fmt.Sprintf("  Org:    %s\n", rec.Alias))
	b.WriteString("\n  Comando sugerido:\n")
	b.WriteString(fmt.Sprintf("  sf project deploy quick --job-id %s --target-org %s\n", rec.JobID, rec.Alias))

	if !allowed {
		b.WriteString("\n  " + mark("i") + " Modo solo sugerido: la ejecución está deshabilitada (allowExecution/allowProduction). El comando anterior NO se ejecuta.\n")
	} else {
		b.WriteString(fmt.Sprintf("\n  Escribe %s para confirmar la ejecución:\n", quickDeployConfirmWord))
		b.WriteString("  " + m.quickConfirm + "_\n")
	}

	// deploy-gate remediation (resilience review, WARNING): keyQuickDeploy
	// clears quickConfirm the instant a gated Enter fires, BEFORE
	// gateCheckCmd's several sequential gh reads land — with no indicator the
	// cleared confirm buffer above makes the screen look frozen for that
	// whole async window, which is what made a re-typed DESPLEGAR+Enter
	// during it realistic (the CRITICAL double-fire fix in keyQuickDeploy's
	// in-flight guard). Surface the wait explicitly instead of silence.
	if m.gateCheckingRunID != "" {
		b.WriteString("\n  " + styleDim.Render("Verificando gate (aprobaciones · threads · validación · firma)…") + "\n")
	}

	if m.gateCheckingRunID != "" || m.quickDeployingRunID != "" {
		b.WriteString("  " + spinnerView(m.spinnerFrame) + "\n")
	}

	if m.quickErr != nil {
		b.WriteString("\n  " + mark("XX") + " El quick deploy falló (el run NO se marca como desplegado):\n")
		b.WriteString("  " + m.quickErr.Error() + "\n")
	}
	if m.notice != "" {
		b.WriteString("\n  " + m.notice + "\n")
	}
	b.WriteString(m.footerLine())
	return b.String()
}

// conditionLabelES maps a gate.Condition.Name English machine key (never
// user-facing on its own) to its Spanish display label — remediation-pass
// readability fix: viewDeployGateBlocked used to inline c.Name verbatim into
// otherwise-Spanish copy. An unrecognized/future name degrades to the raw
// key itself rather than an empty label, so a new condition is never
// rendered as blank.
func conditionLabelES(name string) string {
	switch name {
	case "approvals":
		return "aprobaciones"
	case "threads":
		return "comentarios sin resolver"
	case "validation-comment":
		return "comentario de validación"
	case "signature":
		return "firma"
	case "pr-resolution":
		return "localización de la PR"
	case "gh-availability":
		return "disponibilidad de gh"
	default:
		return name
	}
}

// viewDeployGateBlocked renders deploy-gate's gate-block screen (deploy-gate
// spec: "Gate-Block Screen"): every UNMET condition (m.gateConditions),
// never only the first, each with its own reason — using style.go's
// semantic palette (mark("XX") = styleErr for a failed condition; styleDim
// for the closing "no override" note). There is deliberately no key/hint
// suggesting any way to proceed anyway.
func (m Model) viewDeployGateBlocked() string {
	var b strings.Builder
	b.WriteString(m.screenHeader("Deploy Bloqueado Por Gate"))
	b.WriteString("\n  " + mark("XX") + " El deploy gate bloqueó la ejecución. Condiciones no cumplidas:\n\n")
	for _, c := range m.gateConditions {
		if c.Passed {
			continue
		}
		b.WriteString(fmt.Sprintf("  %s %s: %s\n", mark("XX"), conditionLabelES(c.Name), c.Detail))
	}
	b.WriteString("\n  " + styleDim.Render("No hay ninguna opción para omitir este bloqueo desde la app.") + "\n")
	b.WriteString(m.footerLine())
	return b.String()
}

func (m Model) viewValidationResult() string {
	var b strings.Builder
	// D4 (deploy-error-detail): SucceededPartial gets a DISTINCT header +
	// amber callout — never the plain-success rendering. terminalState
	// (app.go) still folds SucceededPartial into StateSucceeded (no new
	// app State); this is a byte-local callout on the existing screen.
	partial := m.state == StateSucceeded && m.report.Status == "SucceededPartial"
	if partial {
		b.WriteString(m.screenHeader("Validación Parcialmente Exitosa"))
		b.WriteString("\n  " + mark("!!") + " Resultado PARCIAL: algunos componentes o tests no pasaron. Revisa el detalle abajo.\n")
	} else {
		b.WriteString(m.screenHeader("Resultado De Validación"))
	}
	v := classify(m.report)
	b.WriteString(failureBlock(v, m.width))
	b.WriteString(m.validationBodyFor(v.isFailure() && v.kind == causeCanceled))
	if m.timedOut {
		b.WriteString("\n  " + mark("XX") + " Timeout: la validación no alcanzó un estado terminal a tiempo.\n")
	}
	// Only a successful validation with a real promotion branch offers push
	// (HU-014 AC1/AC2): Failed and Canceled stay quit-only, and a standalone
	// validate (empty PromotionBranch — HU-018) has no branch to push, so it
	// must not advertise push either (adversarial-review Finding 3).
	if v, ok := m.deleteConfirmView(); ok {
		b.WriteString(v)
		return b.String()
	}
	b.WriteString(m.deployOfferLine())
	b.WriteString(m.noticeLine())
	b.WriteString(m.footerLine())
	return b.String()
}

// deployOfferLine is the result screen's quick-deploy offer (available) or its
// unavailable reason; empty for gated/production targets (no IO: View-safe).
func (m Model) deployOfferLine() string {
	switch offer, reason := m.resultOffer(); offer {
	case offerAvailable:
		return "\n  " + mark("i") + " Entorno sin gate: x despliega esta validación (quick deploy, requiere DESPLEGAR)\n"
	case offerUnavailable:
		return "\n  " + mark("i") + " Despliegue no disponible: " + reason + "\n"
	}
	return ""
}

// viewPushPreparation renders HU-014's push + PR-preparation screen (mockup
// docs/MOCKUPS_TUI.md "Push Y PR"): the local/target branches and job id, the
// push command, and — once the push completes — the PR data and gh branch. It
// renders by pushPhase so the two side-effect confirmations (push, PR) are
// always shown before they run.
func (m Model) viewPushPreparation() string {
	var b strings.Builder
	b.WriteString(m.screenHeader("Push Y PR"))
	b.WriteString("\n  Validación exitosa\n\n")
	b.WriteString(fmt.Sprintf("  Branch local:  %s\n", m.plan.PromotionBranch))
	b.WriteString(fmt.Sprintf("  Target branch: %s\n", m.plan.TargetBranch))
	if m.jobID != "" {
		b.WriteString(fmt.Sprintf("  Job Id:        %s\n", m.jobID))
	}
	b.WriteString("\n  Comando:\n")
	b.WriteString("  git push -u origin " + m.plan.PromotionBranch + "\n")

	switch m.pushPhase {
	case pushConfirm:
		if m.pushErr != nil {
			b.WriteString("\n  " + mark("XX") + " El push falló (el flujo sigue vivo):\n")
			b.WriteString("  " + m.pushErr.Error() + "\n")
		}
		b.WriteString(m.footerLine())
	case pushPushing:
		b.WriteString("\n  Ejecutando push...\n  " + spinnerView(m.spinnerFrame) + "\n")
		b.WriteString(m.footerLine())
	case pushReady, pushPRConfirm, pushPRCreating:
		b.WriteString(m.viewPRData())
	default:
		b.WriteString(m.footerLine())
	}
	return b.String()
}

// viewPRData renders the post-push PR block: the suggested base/compare/title
// (always shown after a successful push, HU-014 AC4) and the gh branch —
// authed offers `gh pr create` behind an explicit confirm; absent/
// unauthenticated shows the compare URL derived from origin (or the raw origin
// + manual data when the origin form is unrecognized).
func (m Model) viewPRData() string {
	var b strings.Builder
	title := m.effectiveTitle()

	b.WriteString("\n  PR sugerido:\n")
	b.WriteString("  base:    " + m.plan.TargetBranch + "\n")
	b.WriteString("  compare: " + m.plan.PromotionBranch + "\n")
	b.WriteString("  título:  " + title + "\n")
	b.WriteString(m.viewAIBlock())

	// The shown command mirrors createPRCmd's actual invocation exactly
	// (createPRCmd's contract: the displayed command must never drift from
	// the executed one) — including --body, sourced from the SAME
	// effectiveDescription() createPRCmd calls. %q safely escapes any
	// newline in a multi-line AI description.
	ghCmd := fmt.Sprintf("gh pr create --base %s --head %s --title %q --body %q", m.plan.TargetBranch, m.plan.PromotionBranch, title, m.effectiveDescription())

	if m.authState == github.AuthAuthenticated {
		b.WriteString("\n  gh detectado y autenticado. Comando de PR:\n")
		b.WriteString("  " + ghCmd + "\n")
		switch {
		case m.prURL != "" && m.prExisting:
			// incremental-promotion: a PR already OPEN for this reused
			// branch — creation was skipped entirely; the confirmed push
			// already updated it (spec: "the existing PR URL is shown").
			b.WriteString("\n  " + mark("OK") + " PR existente (ya actualizado con el push):\n")
			b.WriteString("  " + m.prURL + "\n")
			b.WriteString(m.footerLine())
		case m.prURL != "":
			b.WriteString("\n  " + mark("OK") + " PR creado:\n")
			b.WriteString("  " + m.prURL + "\n")
			b.WriteString(m.footerLine())
		case m.pushPhase == pushPRConfirm && m.aiPending:
			// A suggestion is still generating: never-silently-skip fix
			// blocks creation until it lands or the user backs out.
			b.WriteString("\n  Esperando sugerencia IA...\n")
			b.WriteString(m.footerLine())
		case m.pushPhase == pushPRConfirm && m.aiTitle != "" && !m.aiAccepted:
			// A suggestion is ready but unaccepted: the AI title/description
			// are already shown by viewAIBlock above — ask explicitly instead
			// of defaulting to the formula title (never-silently-skip fix).
			b.WriteString("\n  ¿Crear la PR con la sugerencia IA?\n")
			b.WriteString(m.footerLine())
		case m.pushPhase == pushPRConfirm:
			b.WriteString("\n  ¿Confirmar creación del PR con gh?\n")
			b.WriteString(m.footerLine())
		case m.pushPhase == pushPRCreating:
			b.WriteString("\n  Creando PR...\n  " + spinnerView(m.spinnerFrame) + "\n")
			b.WriteString(m.footerLine())
		default: // pushReady
			if m.prErr != nil {
				b.WriteString("\n  " + mark("XX") + " La creación del PR falló (crea el PR manualmente con los datos de arriba):\n")
				b.WriteString("  " + m.prErr.Error() + "\n")
			}
			b.WriteString(m.footerLine())
		}
		return b.String()
	}

	// Compare-URL fallback: gh absent, present-unauthenticated or timed out.
	b.WriteString(m.deliveredWithoutPR())
	switch m.authState {
	case github.AuthUnauthenticated:
		b.WriteString("\n  gh detectado pero sin autenticar. Abre el PR en el navegador:\n")
	case github.AuthTimedOut:
		b.WriteString("\n  No se pudo verificar gh (tiempo agotado). Abre el PR en el navegador:\n")
	default:
		b.WriteString("\n  gh no disponible. Abre el PR en el navegador:\n")
	}
	if m.compareURL != "" {
		b.WriteString("  " + m.compareURL + "\n")
	} else {
		if m.originURL != "" {
			b.WriteString("  origin: " + m.originURL + "\n")
		}
		if m.remoteErr != nil {
			b.WriteString("  (no se pudo leer origin: " + m.remoteErr.Error() + ")\n")
		}
		b.WriteString("  Crea el PR manualmente con base/compare/título de arriba.\n")
	}
	b.WriteString(m.footerLine())
	return b.String()
}

// deleteConfirmView renders the inline current-branch delete confirmation
// (Succeeded/Aborted, reached by `d`): a visible prompt naming the branch and
// a footer listing exactly the keys that act. ok is false when no
// confirmation is active.
func (m Model) deleteConfirmView() (string, bool) {
	switch m.cleanupPhase {
	case cleanupConfirm:
		return fmt.Sprintf("\n  ¿Borrar la rama %s?\n", m.plan.PromotionBranch) +
			m.footerLine(), true
	case cleanupStrongConfirm:
		return fmt.Sprintf("\n  La rama %s tiene commits sin pushear. Escribe BORRAR para confirmar:\n", m.plan.PromotionBranch) +
			"  " + m.deleteConfirm + "_\n" + m.noticeLine() + m.footerLine(), true
	}
	return "", false
}

// viewAIBlock renders the ai-pr-summary on-demand affordance shown on
// viewPRData (task 4.10/4.11): absent entirely when no
// Deps.GenerateSummary is configured (spec: "No ai config leaves pushReady
// unchanged" — every pre-existing pushReady screen is byte-for-byte
// unaffected), otherwise one of four states — no suggestion yet (request
// hint), pending (in-flight indicator), generated-but-unaccepted (shown for
// review + accept hint, but NOT yet the effective title — design ADR-3),
// or accepted (confirmation; effectiveTitle() already reflects it in every
// other slot on this screen).
func (m Model) viewAIBlock() string {
	if m.deps.GenerateSummary == nil {
		return ""
	}

	var b strings.Builder
	b.WriteString("\n  Sugerencia IA:\n")
	switch {
	case m.aiAccepted:
		b.WriteString("  " + mark("OK") + " sugerencia aceptada (título de arriba)\n")
	case m.aiPending:
		b.WriteString("  Generando sugerencia...\n")
	case m.aiTitle != "":
		b.WriteString("  " + m.aiTitle + "\n")
		if m.aiDescription != "" {
			b.WriteString("  " + m.aiDescription + "\n")
		}
		b.WriteString("  a aceptar esta sugerencia (el título de arriba no cambia hasta aceptar)\n")
	default:
		b.WriteString("  a solicitar una sugerencia de título/descripción\n")
	}
	return b.String()
}

// coverageGatePercent/coverageMaxRows are D3's bounded per-class coverage
// render limits (deploy-error-detail): only classes below the gate render,
// worst-first, capped so the TUI never floods on a large codeCoverage[].
const (
	coverageGatePercent = 75
	coverageMaxRows     = 10
)

// belowGateCoverage filters coverage to entries below coverageGatePercent,
// sorted worst-first (lowest Percent() first) — a pure function (D3) so the
// selection/ordering logic is directly unit-testable without rendering.
func belowGateCoverage(coverage []salesforce.CodeCoverageResult) []salesforce.CodeCoverageResult {
	var below []salesforce.CodeCoverageResult
	for _, c := range coverage {
		// A class with NumLocations==0 has no executable locations at all —
		// it is vacuously covered, not a genuine 0% culprit (reliability bug
		// fix). Percent()'s divide-by-zero guard returns 0 for it, which
		// would otherwise sort it FIRST (worst) and displace a real
		// low-coverage class out of the capped rows into "+K más".
		if c.NumLocations == 0 {
			continue
		}
		if c.Percent() < coverageGatePercent {
			below = append(below, c)
		}
	}
	sort.SliceStable(below, func(i, j int) bool {
		return below[i].Percent() < below[j].Percent()
	})
	return below
}

// hasCoverageDetail reports whether r carries any coverage-specific detail
// validationBody's "Cobertura de código" section renders: a legacy
// CodeCoverageWarnings entry, a class below the coverage gate (belowGate —
// pass belowGateCoverage(r.CodeCoverage), already computed by the caller so
// it is derived only once), or a Flow coverage warning. It is the single
// source of truth for "coverage section renders", shared with
// hasStructuredFailureDetail below (readability remediation) so the two can
// never diverge.
func hasCoverageDetail(r salesforce.DeployReport, belowGate []salesforce.CodeCoverageResult) bool {
	return len(r.CodeCoverageWarnings) > 0 || len(belowGate) > 0 || len(r.FlowCoverageWarnings) > 0
}

// hasStructuredFailureDetail reports whether r carries ANY structured
// failure detail validationBody can render — component/test failures, an
// org-level error message, or coverage detail (hasCoverageDetail) — and
// gates the "sin detalle estructurado" fallback (readability remediation,
// finding WARNING+SUGGESTION: the fallback guard used to enumerate its own
// condition separately from the coverage section's, and the two diverged —
// a Failed report whose ONLY detail was a below-gate class or a Flow
// warning rendered BOTH the coverage detail AND the contradictory no-detail
// fallback). Deriving the fallback from the SAME hasCoverageDetail call the
// section-render decision uses makes that divergence structurally
// impossible: the fallback can never contradict a section that actually
// rendered.
func hasStructuredFailureDetail(r salesforce.DeployReport, belowGate []salesforce.CodeCoverageResult) bool {
	return len(r.ComponentFailures) > 0 ||
		len(r.TestFailures) > 0 ||
		hasCoverageDetail(r, belowGate) ||
		r.ErrorMessage != ""
}

// componentFailureLocation formats a ComponentFailure's file location as
// fileName[:lineNumber[:columnNumber]] (deploy-error-detail gap 1), empty
// when FileName is absent (legacy/backward-compatible report).
func componentFailureLocation(f salesforce.ComponentFailure) string {
	if f.FileName == "" {
		return ""
	}
	loc := f.FileName
	if f.LineNumber > 0 {
		loc += fmt.Sprintf(":%d", f.LineNumber)
		if f.ColumnNumber > 0 {
			loc += fmt.Sprintf(":%d", f.ColumnNumber)
		}
	}
	return loc
}

// firstStackFrame returns the first line of a (possibly multi-line) stack
// trace (D2, deploy-error-detail): the throw site is the actionable datum,
// the full trace is reachable via the persisted report path.
func firstStackFrame(stackTrace string) string {
	if nl := strings.IndexByte(stackTrace, '\n'); nl >= 0 {
		return stackTrace[:nl]
	}
	return stackTrace
}

// validationBody renders the shared live/terminal progress body: job id,
// status, component/test counters, metadata errors and failed tests (HU-011).
func (m Model) validationBody() string { return m.validationBodyFor(false) }

// validationBodyFor is validationBody; skipCancel drops the "Cancelado por:"
// section line when the screen already shows it in the failure headline.
func (m Model) validationBodyFor(skipCancel bool) string {
	var b strings.Builder
	r := m.report
	if m.jobID != "" {
		b.WriteString(fmt.Sprintf("\n  Job: %s\n", m.jobID))
	}
	b.WriteString(fmt.Sprintf("  Estado: %s\n", r.Status))
	b.WriteString(reportSections(r, skipCancel, m.width))
	// D5: the latest persisted report path, muted — shown on any terminal
	// screen (Succeeded/SucceededPartial/Failed/Canceled, including a
	// timeout, which also lands on StateFailed) but NOT while still live
	// polling, replacing the prior dead-end hint above.
	if m.state != StateValidationPolling && m.reportPath != "" {
		b.WriteString("\n  " + styleDim.Render("Reporte completo: "+m.displayPath(m.reportPath)) + "\n")
	}
	return b.String()
}

// reportSections renders the report-derived body shared by the live/terminal
// progress screens and the run detail: component/test counters, metadata
// errors, failed tests, coverage, org error, cancel attribution and the
// no-structured-detail fallback. Output is byte-identical to the former inline
// body (pinned by TestValidationBody_GoldenPinned).
func reportSections(r salesforce.DeployReport, skipCancel bool, width int) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("  Componentes: %d/%d (errores: %d)\n", r.NumberComponentsDeployed, r.NumberComponentsTotal, r.NumberComponentErrors))
	b.WriteString(fmt.Sprintf("  Tests: %d/%d (errores: %d)\n", r.NumberTestsCompleted, r.NumberTestsTotal, r.NumberTestErrors))

	if len(r.ComponentFailures) > 0 {
		b.WriteString("\n  Errores de metadata:\n")
		for _, f := range r.ComponentFailures {
			// problemType=Warning is labeled distinctly (mark !!) from every
			// other value, including the historical "" (treated as Error) —
			// deploy-error-detail gap 1.
			tok := "XX"
			if f.ProblemType == "Warning" {
				tok = "!!"
			}
			// Remediation (risk WARNING): sanitize f.Message before it reaches
			// the terminal — it is org-sourced text (a co-org user's deploy
			// error), not DeployDeck's own copy.
			line := fmt.Sprintf("  %s %s (%s): %s", mark(tok), f.Component, f.Type, sanitizeTermLine(f.Message))
			if loc := componentFailureLocation(f); loc != "" {
				line += " " + loc
			}
			b.WriteString(wrapLine(line, width) + "\n")
		}
	}
	if len(r.TestFailures) > 0 {
		b.WriteString("\n  Tests fallidos:\n")
		for _, f := range r.TestFailures {
			// Remediation (risk WARNING): f.Message is org-sourced (an Apex
			// assertion/exception message from someone else's run).
			b.WriteString(wrapLine(fmt.Sprintf("  - %s.%s: %s", f.Class, f.Method, sanitizeTermLine(f.Message)), width) + "\n")
			// First stack-trace frame only, muted (D2) — bounded so N tests
			// never flood the TUI; the full trace lives in the report path.
			// Sanitized (risk WARNING) BEFORE styling, same as every other
			// org-sourced field: a crafted StackTrace must not carry escape
			// sequences onto the operator's terminal.
			if f.StackTrace != "" {
				b.WriteString("    " + styleDim.Render(sanitizeTermLine(firstStackFrame(f.StackTrace))) + "\n")
			}
		}
	}
	// Coverage warnings: THIS is the field that carries the real reason for
	// a Failed status caused by insufficient test coverage (bug fix). An
	// empty Name means the warning is org-wide, not tied to one class — it
	// stays visually distinguished from the new per-class % lines below (D3).
	belowGate := belowGateCoverage(r.CodeCoverage)
	if hasCoverageDetail(r, belowGate) {
		b.WriteString("\n  Cobertura de código:\n")
		for _, w := range r.CodeCoverageWarnings {
			label := w.Name
			if label == "" {
				label = "cobertura global"
			}
			// Remediation (risk WARNING): w.Message is org-sourced.
			b.WriteString(wrapLine(fmt.Sprintf("  - [%s] %s", label, sanitizeTermLine(w.Message)), width) + "\n")
		}
		shown := belowGate
		overflow := 0
		if len(shown) > coverageMaxRows {
			overflow = len(shown) - coverageMaxRows
			shown = shown[:coverageMaxRows]
		}
		for _, c := range shown {
			b.WriteString(fmt.Sprintf("  - %s: %d%%\n", c.Name, c.Percent()))
		}
		if overflow > 0 {
			b.WriteString(fmt.Sprintf("  - +%d más\n", overflow))
		}
		// flowCoverageWarnings render inline under this SAME heading
		// (design.md Open Questions: "inline ... prefixed flujo:").
		// Remediation (risk WARNING): w.Message is org-sourced.
		for _, w := range r.FlowCoverageWarnings {
			b.WriteString(wrapLine(fmt.Sprintf("  - flujo: %s: %s", w.FlowName, sanitizeTermLine(w.Message)), width) + "\n")
		}
	}
	// Org-level error (bug fix): surfaces when the failure has no
	// per-component/per-test detail at all, e.g. an errorStatusCode
	// condition. Remediation (risk WARNING): both fields are org-sourced.
	if r.ErrorMessage != "" {
		errMessage := sanitizeTermLine(r.ErrorMessage)
		if r.ErrorStatusCode != "" {
			b.WriteString("\n" + wrapLine(fmt.Sprintf("  %s Error (%s): %s", mark("XX"), sanitizeTermLine(r.ErrorStatusCode), errMessage), width) + "\n")
		} else {
			b.WriteString("\n" + wrapLine(fmt.Sprintf("  %s Error: %s", mark("XX"), errMessage), width) + "\n")
		}
	}
	if r.Status == "Canceled" && r.CanceledByName != "" && !skipCancel {
		b.WriteString(fmt.Sprintf("\n  Cancelado por: %s\n", sanitizeTermLine(r.CanceledByName)))
	}
	// Invariant (bug fix): a Failed report must never render without a
	// reason. If none of the structured reasons above fired, say so
	// explicitly rather than silently showing "Failed" with nothing else.
	// (D5: no more "revisa el JSON crudo" dead-end — the report-path line
	// below is the real, reachable escape hatch.) Remediation (readability
	// WARNING+SUGGESTION): gated by hasStructuredFailureDetail, the SAME
	// predicate the coverage section above derives from (via
	// hasCoverageDetail) — this fallback can never contradict a section that
	// actually rendered, which the old hand-enumerated condition (missing
	// belowGate/FlowCoverageWarnings) could.
	if r.Status == "Failed" && !hasStructuredFailureDetail(r, belowGate) {
		b.WriteString("\n  " + mark("XX") + " La validación falló sin detalle estructurado.\n")
	}
	return b.String()
}

// viewRunHistory renders HU-013's run-history browse + resume-offer screen
// (mockup docs/MOCKUPS_TUI.md "Historial De Runs"): the past runs newest-first
// (date, ticket, target, progress, jobId) with the selected row marked, plus a
// selected-run detail panel (branch, commit count, delta package path). An
// empty history renders no rows and no error. `d` opens StateRunDetail.
func (m Model) viewRunHistory() string {
	var b strings.Builder
	b.WriteString(m.screenHeader("Historial"))
	b.WriteString("\n\n")

	if m.runsLoadErr != nil {
		b.WriteString("  no se pudo cargar el historial: " + m.runsLoadErr.Error() + "\n\n")
	}

	if len(m.runs) == 0 {
		b.WriteString("  (sin runs registrados)\n")
		b.WriteString(m.footerLine())
		return b.String()
	}

	// Column header row (spec: "Labeled Table Column Headers"), aligned to
	// the SAME width specifiers as the data row directly below.
	b.WriteString(fmt.Sprintf("  %s %-16s %-16s %-10s %-12s %s\n", " ", "Fecha", "Ticket", "Destino", "Estado", "Job Id"))

	var rows []string
	for i, rec := range m.runs {
		cursor := " "
		if i == m.runsCursor {
			cursor = ">"
		}
		date := "-"
		if !rec.CreatedAt.IsZero() {
			date = rec.CreatedAt.Format("2006-01-02 15:04")
		}
		// D2 mode-aware render (standalone-modes spec: "Standalone runs
		// render with a mode-distinct label"): a standalone run shows
		// "[delta] <base>"/"[validate] <package basename>" in place of its
		// Ticket/Target columns instead of the meaningless blank "-to-"
		// placeholder a Mode=="validate" run (empty Ticket/Target) would
		// otherwise render. Mode=="" (the historical full-promotion default)
		// keeps its existing Ticket/Target columns unchanged.
		ticketCol, targetCol := rec.Ticket, rec.Target
		switch rec.Mode {
		case "delta":
			ticketCol, targetCol = "[delta] "+rec.Target, ""
		case "validate":
			ticketCol, targetCol = "[validate] "+filepath.Base(rec.ManifestPath), ""
		}
		rows = append(rows, fmt.Sprintf("  %s %-16s %-16s %-10s %-12s %s",
			cursor, date, ticketCol, targetCol, runProgressLabel(rec), rec.JobID))
	}

	var tail strings.Builder
	if m.runsCursor >= 0 && m.runsCursor < len(m.runs) {
		rec := m.runs[m.runsCursor]
		tail.WriteString("\n  Run seleccionado:\n")
		tail.WriteString(fmt.Sprintf("  Branch: %s\n", git.RenderBranchName(m.deps.Config.BranchFormat, rec.Ticket, rec.Target)))
		tail.WriteString(fmt.Sprintf("  Commits: %d\n", len(rec.Commits)))
		// D2: a Mode=="validate" run has no Ticket/Target (never seeded by
		// standalone validation), so runPackagePath would render the
		// meaningless blank "-to-" path; show rec.ManifestPath directly
		// instead. Mode=="delta"/"" both keep runPackagePath — for delta
		// this is now correct by construction since Ticket/Target are
		// non-empty (design's "Dir consistency" decision: deltaCmd's output
		// dir and runPackagePath both derive from the same Ticket/Target).
		packageLine := runPackagePath(m.deps.Config, rec)
		if rec.Mode == "validate" {
			packageLine = rec.ManifestPath
		}
		tail.WriteString(fmt.Sprintf("  Package: %s\n", packageLine))
		if isHeldResumable(rec) && !isResumable(rec, m.repoState) {
			// What Enter rebuilds: the screen the run waits on.
			tail.WriteString(fmt.Sprintf("  En pausa: %s\n", holdLabel(rec)))
		}
		tail.WriteString(m.motivoLine(rec.RunID))
	}
	if m.resume.pending != "" {
		tail.WriteString("\n  Reanudando " + m.resume.pending + "...\n")
	}
	if m.resume.err != nil {
		tail.WriteString("\n" + wrapLine("  "+mark("XX")+" "+m.resume.err.Error(), m.width) + "\n")
	}

	tail.WriteString(m.noticeLine())
	tail.WriteString(m.footerLine())
	b.WriteString(m.windowedRows(b.String(), tail.String(), rows, m.runsCursor))
	b.WriteString(tail.String())
	return b.String()
}

// phaseLabelES maps the persisted run Phase values to their Spanish display
// text; unknown values render raw.
var phaseLabelES = map[string]string{
	"git-conflict": "conflicto",
	"aborted":      "abortado",
	"done":         "completado",
	"validating":   "validando",
}

// runProgressLabel is a history row's progress cell: a run WITH a jobId shows
// its validation status (the last known job state); a run WITHOUT a job shows
// the last flow step reached, i.e. its Phase (run-history spec: "Row Shows
// Progress Reached", HU-013 AC docs/HISTORIAS.md:845).
func runProgressLabel(rec runs.Record) string {
	if rec.JobID != "" {
		if rec.Status != "" {
			return rec.Status
		}
		return "validando"
	}
	if rec.Phase != "" {
		// Display only: the persisted Phase value is data and never changes.
		if es, ok := phaseLabelES[rec.Phase]; ok {
			return es
		}
		return rec.Phase
	}
	if rec.Status != "" {
		return rec.Status
	}
	return "-"
}

// runPackagePath derives the run's delta package.xml path for the detail panel
// (mockup docs/MOCKUPS_TUI.md:383), composed the same way deltaCmd builds the
// sgd output dir: <deltaBaseDir>/<ticket>-to-<target>/package/package.xml.
func runPackagePath(cfg config.Config, rec runs.Record) string {
	return filepath.Join(deltaBaseDir(cfg), rec.Ticket+"-to-"+rec.Target, "package", "package.xml")
}

// viewBranchCleanup renders HU-017's StateBranchCleanup batch screen,
// structurally mirroring viewRunHistory: the orphan deploy/* rows (cursor,
// name, age, pushed/local-only, merged-label) plus the active
// confirm/strongConfirm/pruneConfirm prompt (mirroring viewCancelConfirm's
// typed-buffer echo) or the loading/empty/error state.
func (m Model) viewBranchCleanup() string {
	var b strings.Builder
	b.WriteString(m.screenHeader("Limpieza De Ramas"))

	if m.cleanupPhase == cleanupLoading {
		b.WriteString("\n  Cargando ramas deploy/*...\n  " + spinnerView(m.spinnerFrame) + "\n")
		b.WriteString(m.footerLine())
		return b.String()
	}

	if m.cleanupNotice != "" {
		b.WriteString("\n  " + m.cleanupNotice + "\n")
	}

	if len(m.cleanupBranches) == 0 && m.cleanupPhase != cleanupPruneConfirm {
		if m.cleanupNotice == "" {
			b.WriteString("\n  (sin ramas huerfanas)\n")
		}
		b.WriteString(m.footerLine())
		return b.String()
	}

	b.WriteString("\n")
	// Column header row (spec: "Labeled Table Column Headers"), aligned to
	// the SAME width specifiers as the data row directly below.
	b.WriteString(fmt.Sprintf("  %s %-30s %-10s %-8s %s\n", " ", "Rama", "Antigüedad", "Estado", "Merge"))
	for i, row := range m.cleanupBranches {
		cursor := " "
		if i == m.cleanupCursor {
			cursor = ">"
		}
		push := "sin push"
		if row.Pushed {
			push = "pusheada"
		}
		b.WriteString(fmt.Sprintf("  %s %-30s %-10s %-8s %s\n",
			cursor, row.Name, branchAge(m.now(), row.LastCommit), push, row.MergedLabel))
	}

	switch m.cleanupPhase {
	case cleanupCounting:
		// Review H-1: the unpushed-count query for the captured target is in
		// flight; cursor-move keys are inert until it lands.
		b.WriteString(fmt.Sprintf("\n  Comprobando commits sin pushear en %s...\n", m.cleanupDeleteTarget))
		b.WriteString(m.footerLine())
	case cleanupConfirm:
		b.WriteString(fmt.Sprintf("\n  ¿Borrar la rama %s?\n", m.cleanupDeleteTarget))
		b.WriteString(m.footerLine())
	case cleanupStrongConfirm:
		b.WriteString(fmt.Sprintf("\n  La rama %s tiene commits sin pushear. Escribe BORRAR para confirmar:\n", m.cleanupDeleteTarget))
		b.WriteString("  " + m.deleteConfirm + "_\n")
		b.WriteString(m.footerLine())
	case cleanupPruneConfirm:
		b.WriteString(fmt.Sprintf("\n  ¿Aplicar retención de runs (keepLast=%d, keepDays=%d)?\n",
			m.deps.Config.Runs.KeepLast, m.deps.Config.Runs.KeepDays))
		b.WriteString(m.footerLine())
	default:
		b.WriteString(m.footerLine())
	}
	return b.String()
}

// branchAge renders the whole-day age of a branch's last commit relative to
// now — a zero LastCommit (e.g. an unresolved for-each-ref parse) renders as
// "-" rather than a nonsensical duration, mirroring queueElapsed's same guard.
func branchAge(now, last time.Time) string {
	if last.IsZero() {
		return "-"
	}
	days := int(now.Sub(last).Hours() / 24)
	if days < 0 {
		days = 0
	}
	return fmt.Sprintf("%dd", days)
}

// viewBranchCollision renders incremental-promotion's StateBranchCollision
// decision (spec: "Collision presents all three choices"), following the
// same screenHeader/mark/footer conventions every other confirm screen uses
// (mirrors viewCancelConfirm/viewSourceConfirm's shape).
func (m Model) viewBranchCollision() string {
	var b strings.Builder
	b.WriteString(m.screenHeader("Colisión De Rama"))
	b.WriteString(fmt.Sprintf("\n  %s La rama %s ya existe (local o en origin).\n\n  ¿Qué quieres hacer?\n\n", mark("!!"), m.branchName))
	b.WriteString("  r  reusar la rama existente y añadir solo los commits nuevos\n")
	b.WriteString("  d  borrar la rama existente (local Y remota) y recrearla desde cero — cierra su PR y se pierde su historial\n")
	b.WriteString("  c  cancelar (la rama y su PR quedan intactas)\n")
	if m.notice != "" {
		b.WriteString("\n  " + m.notice + "\n")
	}
	b.WriteString(m.footerLine())
	return b.String()
}

func (m Model) viewVerification() string {
	var b strings.Builder
	b.WriteString(m.screenHeader("Verificación De Promoción"))
	b.WriteString(fmt.Sprintf("\n  Comparando estado final contra origin/%s\n\n", m.plan.TargetBranch))
	if m.verification.OK() {
		b.WriteString("  " + mark("OK") + " Todos los ficheros coinciden con la selección.\n")
	} else {
		for _, w := range m.verification.Warnings() {
			b.WriteString("  " + mark("!!") + " " + w + "\n")
		}
		b.WriteString("\n  El estado resultante de los ficheros marcados no existe en ninguna\n  rama y no ha sido probado. Revisa antes de generar el delta.\n")
	}
	b.WriteString(m.footerLine())
	return b.String()
}
