package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"unicode"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/malavolta/DeployDeck/internal/config"
	"github.com/malavolta/DeployDeck/internal/exec"
	"github.com/malavolta/DeployDeck/internal/git"
	"github.com/malavolta/DeployDeck/internal/jira"
	"github.com/malavolta/DeployDeck/internal/prereq"
	"github.com/malavolta/DeployDeck/internal/secret"
)

// The two prompts of `jira login`. Both go to stderr, so stdout carries
// only the result.
const (
	jiraEmailPrompt = "Email de la cuenta Atlassian: "
	jiraTokenPrompt = "Token (no se muestra al pegar): "
)

// jiraNoStoreHint is written to stderr when the credential store refuses
// the token: the environment variables are the supported way out, never a
// file.
const jiraNoStoreHint = "Sin almacén de credenciales disponible: usar " + jira.EnvHost + ", " + jira.EnvEmail + " y " + jira.EnvToken + "."

// jiraDeps is everything the jira commands touch outside the process: the
// credential store, the environment, the network and the terminal. The
// cores below receive ALL of it by parameter, so tests never reach the real
// keychain, the real network or a real terminal.
type jiraDeps struct {
	Store      secret.Store                        // production: secret.NewKeyring()
	Getenv     func(string) string                 // production: os.Getenv
	HTTPClient *http.Client                        // production: nil (jira.NewClient builds its own)
	In         io.Reader                           // production: os.Stdin
	IsTerminal func() bool                         // production: stdin is a terminal
	ReadSecret func(prompt string) (string, error) // production: prints prompt to stderr, reads with echo off
}

// defaultJiraDeps returns the production collaborators. It is the ONLY place
// the jira commands get the operating system's credential store from, and
// only main() references it: a command tree built without Deps.Jira (every
// test) fails with errNoJiraDeps instead of falling back to the keychain.
func defaultJiraDeps() jiraDeps {
	return jiraDeps{
		Store:      secret.NewKeyring(),
		Getenv:     os.Getenv,
		HTTPClient: nil,
		In:         os.Stdin,
		IsTerminal: func() bool { return term.IsTerminal(int(os.Stdin.Fd())) },
		ReadSecret: func(prompt string) (string, error) {
			fmt.Fprint(os.Stderr, prompt)
			secret, err := term.ReadPassword(int(os.Stdin.Fd()))
			// Echo is off, so the user's Enter printed no newline.
			fmt.Fprintln(os.Stderr)
			return string(secret), err
		},
	}
}

var errNoJiraDeps = errors.New("jira: no dependencies configured")

// newJiraCmd builds the `jira` command group (jira-auth, HU-022). Its
// collaborators come from deps.Jira, the way doctor's come from
// deps.NewChecker.
func newJiraCmd(deps Deps) *cobra.Command {
	jiraCmd := &cobra.Command{
		Use:          "jira",
		Short:        "Manage the Jira credentials DeployDeck uses",
		SilenceUsage: true,
	}
	jiraCmd.AddCommand(newJiraLoginCmd(deps), newJiraLogoutCmd(deps), newJiraStatusCmd(deps))
	return jiraCmd
}

// jiraCommandInputs gathers what every jira RunE needs: the working
// directory and the injected collaborators.
func jiraCommandInputs(deps Deps, command string) (string, jiraDeps, error) {
	if deps.Jira == nil {
		return "", jiraDeps{}, errNoJiraDeps
	}
	dir, err := os.Getwd()
	if err != nil {
		return "", jiraDeps{}, fmt.Errorf("%s: resolving working directory: %w", command, err)
	}
	return dir, deps.Jira(), nil
}

// newJiraLoginCmd builds `jira login`. There is deliberately no flag or
// argument that carries the token: a process argument list is visible to
// other processes and ends up in the shell history.
func newJiraLoginCmd(deps Deps) *cobra.Command {
	var opts jiraLoginOptions
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Verify a Jira API token and keep it in the system credential store",
		Long: "Asks for the Atlassian account e-mail and a classic API token, checks them against\n" +
			"the Jira server of deploydeck.yaml (jira.server) and, only when Jira accepts them,\n" +
			"keeps the token in the operating system's credential store.\n\n" +
			"The token is typed or pasted at a hidden prompt, or read from standard input with\n" +
			"--token-stdin (hidden as well when standard input is a terminal).\n" +
			"It is never taken from the command line.",
		Args:         jiraNoArgs("jira login: takes no arguments (the token is never passed on the command line; use the prompt or --token-stdin)"),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			dir, jd, err := jiraCommandInputs(deps, "jira login")
			if err != nil {
				return err
			}
			opts.EmailSet = cmd.Flags().Changed("email")
			return runJiraLogin(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr(), dir, jd, opts)
		},
	}
	// pflag's parse errors quote the rejected value (`--token-stdin=<pasted
	// token>` is a plausible slip), so they are replaced by a fixed message.
	cmd.SetFlagErrorFunc(func(*cobra.Command, error) error {
		return errors.New("jira login: invalid flags (the token is never passed on the command line); see: deploydeck jira login --help")
	})
	cmd.Flags().StringVar(&opts.Email, "email", "", "Atlassian account e-mail (skips the e-mail prompt)")
	cmd.Flags().BoolVar(&opts.TokenStdin, "token-stdin", false, "read the token from standard input (first line); requires the e-mail flag")
	return cmd
}

func newJiraLogoutCmd(deps Deps) *cobra.Command {
	return &cobra.Command{
		Use:          "logout",
		Short:        "Delete the stored Jira token of the configured server",
		Args:         jiraNoArgs("jira logout: takes no arguments"),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			dir, jd, err := jiraCommandInputs(deps, "jira logout")
			if err != nil {
				return err
			}
			return runJiraLogout(cmd.OutOrStdout(), dir, jd)
		},
	}
}

func newJiraStatusCmd(deps Deps) *cobra.Command {
	return &cobra.Command{
		Use:          "status",
		Short:        "Show where the Jira credentials come from and whether Jira accepts them",
		Args:         jiraNoArgs("jira status: takes no arguments"),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			dir, jd, err := jiraCommandInputs(deps, "jira status")
			if err != nil {
				return err
			}
			return runJiraStatus(cmd.Context(), cmd.OutOrStdout(), dir, jd)
		},
	}
}

// jiraNoArgs rejects positional arguments with a FIXED message. cobra.NoArgs
// is not used because its error quotes the offending argument, and the
// likeliest stray argument of `jira login` is a pasted token.
func jiraNoArgs(message string) cobra.PositionalArgs {
	return func(_ *cobra.Command, args []string) error {
		if len(args) > 0 {
			return errors.New(message)
		}
		return nil
	}
}

// jiraLoginOptions are `jira login`'s flags. EmailSet tells an explicitly
// empty --email (an error) from an absent one (prompt for it).
type jiraLoginOptions struct {
	Email      string
	EmailSet   bool
	TokenStdin bool
}

// loadJiraConfig resolves dir's configuration exactly as runPrune does and
// returns its jira section. Loading does not validate, so the section is
// validated here, before the caller prompts, sends a request or touches the
// credential store (S5b); it then fails when jira.server is not set. command
// is the error prefix ("jira login", …).
func loadJiraConfig(command, dir string) (config.JiraConfig, error) {
	_, cfg, err := resolveRoots(context.Background(), git.New(exec.NewOSRunner()), dir)
	if err != nil {
		return config.JiraConfig{}, fmt.Errorf("%s: %w", command, err)
	}
	if err := cfg.Jira.Validate(); err != nil {
		return config.JiraConfig{}, fmt.Errorf("%s: %w", command, err)
	}
	if cfg.Jira.Server == "" {
		return config.JiraConfig{}, fmt.Errorf("%s: jira.server is not configured in %s", command, config.FileName)
	}
	return cfg.Jira, nil
}

// runJiraLogin is the testable core of `deploydeck jira login`: it reads
// the e-mail and the token, verifies them against Jira (identity first,
// then the project when jira.project is set) and only then saves them.
// Nothing is printed to stdout and nothing is saved until every check has
// passed; stderr carries the e-mail prompt and, when the credential store
// fails, the hint about the environment variables.
func runJiraLogin(ctx context.Context, stdout, stderr io.Writer, dir string, deps jiraDeps, opts jiraLoginOptions) error {
	cfg, err := loadJiraConfig("jira login", dir)
	if err != nil {
		return err
	}

	if opts.TokenStdin && !opts.EmailSet {
		return errors.New("jira login: --token-stdin requires --email")
	}
	if !opts.TokenStdin && !deps.IsTerminal() {
		return errors.New("jira login: standard input is not a terminal; use --token-stdin")
	}

	email := opts.Email
	if !opts.EmailSet {
		fmt.Fprint(stderr, jiraEmailPrompt)
		if email, err = readLine(deps.In); err != nil {
			return fmt.Errorf("jira login: reading the e-mail: %w", err)
		}
	}

	// The echoing line reader is used only for a token that is piped in.
	// At a terminal the token is always read with echo off, --token-stdin
	// included: typed or pasted there it would otherwise stay on screen.
	var token string
	if opts.TokenStdin && !deps.IsTerminal() {
		token, err = readLine(deps.In)
	} else {
		token, err = deps.ReadSecret(jiraTokenPrompt)
	}
	// From here on the token is in hand: every error and every piece of
	// remote text goes through redact before it can be shown.
	email, token = strings.TrimSpace(email), strings.TrimSpace(token)
	redact := newJiraRedactor(email, token)
	if err != nil {
		return redact.err(fmt.Errorf("jira login: reading the token: %w", err))
	}

	if email == "" {
		return errors.New("jira login: email is required")
	}
	if token == "" {
		return errors.New("jira login: token is required")
	}

	// The client is built from what was just typed, never from the store or
	// the environment: login verifies THESE credentials.
	client, err := jira.NewClient(cfg.Server, jira.Credentials{Email: email, Token: token}, deps.HTTPClient)
	if err != nil {
		return redact.err(fmt.Errorf("jira login: %w", err))
	}

	user, err := client.Myself(ctx)
	if errors.Is(err, jira.ErrUnauthorized) {
		return errors.New("jira login: Jira rejected the credentials (check the e-mail and that the token is a classic API token)")
	}
	if err != nil {
		return redact.err(fmt.Errorf("jira login: %w", err))
	}

	if cfg.Project != "" {
		visible, err := client.ProjectVisible(ctx, cfg.Project)
		if err != nil {
			return redact.err(fmt.Errorf("jira login: %w", err))
		}
		if !visible {
			return fmt.Errorf("jira login: authenticated, but project %s is not visible to this account", cfg.Project)
		}
	}

	if err := jira.Save(cfg.Host(), deps.Store, email, token); err != nil {
		fmt.Fprintln(stderr, jiraNoStoreHint)
		// jira.Save wraps the store's error; the store's own message is the
		// cause worth showing.
		cause := errors.Unwrap(err)
		if cause == nil {
			cause = err
		}
		return redact.err(fmt.Errorf("jira login: saving the token: %w", cause))
	}

	fmt.Fprintf(stdout, "Servidor   %s\n", displayServer(cfg))
	fmt.Fprintf(stdout, "Usuario    %s\n", redact.text(printable(user.DisplayName)))
	fmt.Fprintln(stdout, "✔ Autenticado")
	if cfg.Project != "" {
		fmt.Fprintf(stdout, "✔ Proyecto %s visible\n", cfg.Project)
	}
	fmt.Fprintln(stdout, "Token guardado en el almacén de credenciales del sistema.")
	return nil
}

// runJiraLogout is the testable core of `deploydeck jira logout`: it
// deletes the configured server's entry. Having had none is not a failure.
func runJiraLogout(stdout io.Writer, dir string, deps jiraDeps) error {
	cfg, err := loadJiraConfig("jira logout", dir)
	if err != nil {
		return err
	}

	err = jira.Forget(cfg.Host(), deps.Store)
	switch {
	case err == nil:
		fmt.Fprintln(stdout, "Token de Jira eliminado del almacén de credenciales.")
		return nil
	case errors.Is(err, secret.ErrNotFound):
		fmt.Fprintln(stdout, "No había token de Jira guardado.")
		return nil
	default:
		return fmt.Errorf("jira logout: %w", err)
	}
}

// runJiraStatus is the testable core of `deploydeck jira status`. It is
// read-only: it resolves the credentials (environment first, then the
// credential store), says where they came from and runs the same two checks
// as login. It never prints the token.
func runJiraStatus(ctx context.Context, stdout io.Writer, dir string, deps jiraDeps) error {
	cfg, err := loadJiraConfig("jira status", dir)
	if err != nil {
		return err
	}

	creds, err := jira.Resolve(cfg.Host(), deps.Getenv, deps.Store)
	if err != nil {
		return fmt.Errorf("jira status: %w", err)
	}
	redact := newJiraRedactor(creds.Email, creds.Token)

	fmt.Fprintf(stdout, "Servidor      %s\n", displayServer(cfg))

	var source string
	switch creds.Source {
	case jira.SourceEnvironment:
		source = "variables de entorno"
	case jira.SourceKeyring:
		source = "almacén del sistema"
	default:
		fmt.Fprintln(stdout, "Credenciales  ninguna — ejecutar: deploydeck jira login")
		return errors.New("jira status: no credentials")
	}
	fmt.Fprintf(stdout, "Credenciales  %s (%s)\n", source, redact.text(printable(creds.Email)))

	client, err := jira.NewClient(cfg.Server, creds, deps.HTTPClient)
	if err != nil {
		return redact.err(fmt.Errorf("jira status: %w", err))
	}

	user, err := client.Myself(ctx)
	if errors.Is(err, jira.ErrUnauthorized) {
		fmt.Fprintln(stdout, "✗ Jira rechaza las credenciales")
		return errors.New("jira status: credentials rejected")
	}
	if err != nil {
		return redact.err(fmt.Errorf("jira status: %w", err))
	}
	fmt.Fprintf(stdout, "✔ Autenticado como %s\n", redact.text(printable(user.DisplayName)))

	if cfg.Project == "" {
		return nil
	}
	visible, err := client.ProjectVisible(ctx, cfg.Project)
	if err != nil {
		return redact.err(fmt.Errorf("jira status: %w", err))
	}
	if !visible {
		fmt.Fprintf(stdout, "✗ Proyecto %s no visible\n", cfg.Project)
		return errors.New("jira status: project not visible")
	}
	fmt.Fprintf(stdout, "✔ Proyecto %s visible\n", cfg.Project)
	return nil
}

// composeJiraConnect builds prereq.Checker.Jira, the connector behind the
// doctor's Jira check: it resolves the credentials exactly as `jira status`
// does and returns a REST client for them plus their source. A nil session
// with a nil error means there are no credentials.
func composeJiraConnect(getenv func(string) string, store secret.Store, httpClient *http.Client) func(config.JiraConfig) (prereq.JiraSession, jira.Source, error) {
	return func(cfg config.JiraConfig) (prereq.JiraSession, jira.Source, error) {
		creds, err := jira.Resolve(cfg.Host(), getenv, store)
		if err != nil {
			return nil, jira.SourceNone, err
		}
		if creds.Source == jira.SourceNone {
			return nil, jira.SourceNone, nil
		}
		client, err := jira.NewClient(cfg.Server, creds, httpClient)
		if err != nil {
			return nil, jira.SourceNone, err
		}
		return client, creds.Source, nil
	}
}

// displayServer is the configured server as shown to the user, without the
// lone trailing slash the config validation tolerates.
func displayServer(cfg config.JiraConfig) string {
	return strings.TrimSuffix(cfg.Server, "/")
}

// readLine reads r up to and excluding the first newline (or the end of
// the input) one byte at a time, so nothing after that line is consumed:
// the token prompt that follows the e-mail prompt reads the terminal
// itself, and a buffered reader would swallow type-ahead meant for it.
func readLine(r io.Reader) (string, error) {
	var line []byte
	buf := make([]byte, 1)
	for {
		n, err := r.Read(buf)
		if n == 1 {
			if buf[0] == '\n' {
				return string(line), nil
			}
			line = append(line, buf[0])
		}
		if err == io.EOF {
			return string(line), nil
		}
		if err != nil {
			return "", err
		}
	}
}

// printable drops control characters from text that is about to be written
// to the terminal (a display name comes from the network), so it cannot
// carry escape sequences or fake extra output lines.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

// jiraRedactor is the last line of defence of S3's "the token is never
// written to stdout, stderr or an error": internal/jira and internal/secret
// already keep the token out of their errors, and this covers what they
// cannot vouch for — a credential-store backend whose error quotes the
// value it was given, or a server that echoes the Authorization header into
// a field DeployDeck prints.
type jiraRedactor struct {
	secrets []string
}

func newJiraRedactor(email, token string) jiraRedactor {
	if token == "" {
		return jiraRedactor{}
	}
	pair := []byte(email + ":" + token)
	plain := []string{
		base64.StdEncoding.EncodeToString(pair),
		base64.RawStdEncoding.EncodeToString(pair),
		base64.URLEncoding.EncodeToString(pair),
		base64.RawURLEncoding.EncodeToString(pair),
		token,
	}

	// A backend that quotes the JSON value it was given shows each secret
	// as JSON encodes it, which differs from the plain text as soon as it
	// has a character JSON escapes. Those forms go first: the plain token
	// can be a substring of one of them, never the other way round.
	var r jiraRedactor
	for _, secret := range plain {
		for _, escapeHTML := range []bool{true, false} {
			if escaped := jsonEscaped(secret, escapeHTML); escaped != secret {
				r.secrets = append(r.secrets, escaped)
			}
		}
	}
	r.secrets = append(r.secrets, plain...)
	return r
}

// jsonEscaped returns s as a JSON string literal without the surrounding
// quotes: what json.Marshal writes for it when escapeHTML is true (`&`, `<`
// and `>` as \u00XX), or an encoder with HTML escaping turned off otherwise.
func jsonEscaped(s string, escapeHTML bool) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(escapeHTML)
	if enc.Encode(s) != nil {
		return s
	}
	// Encode writes `"…"` and a newline. The quotes are sliced off, not
	// trimmed: the literal may itself end in an escaped quote.
	literal := strings.TrimSuffix(buf.String(), "\n")
	if len(literal) < 2 {
		return s
	}
	return literal[1 : len(literal)-1]
}

// text returns s with every form of the secret replaced.
func (r jiraRedactor) text(s string) string {
	for _, secret := range r.secrets {
		s = strings.ReplaceAll(s, secret, "[redacted]")
	}
	return s
}

// err returns e unchanged when it is clean. Otherwise it returns a NEW
// error carrying only the redacted message: the original, which still holds
// the secret, must not stay reachable through Unwrap.
func (r jiraRedactor) err(e error) error {
	message := e.Error()
	if clean := r.text(message); clean != message {
		return errors.New(clean)
	}
	return e
}
