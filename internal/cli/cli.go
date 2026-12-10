package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/parabol123654/velo/internal/agent"
	"github.com/parabol123654/velo/internal/client"
	"github.com/parabol123654/velo/internal/db"
	"github.com/parabol123654/velo/internal/mcp"
	"github.com/parabol123654/velo/internal/server"
	"github.com/parabol123654/velo/internal/version"
	"github.com/parabol123654/velo/web"
)

func Run(args []string) error {
	if len(args) > 0 && (args[0] == "login" || args[0] == "setup") {
		return run(args) // their errors already say how to log in
	}
	return withHints(run(args))
}

func run(args []string) error {
	if len(args) == 0 {
		printUsage()
		return nil
	}

	switch args[0] {
	case "serve":
		return runServe(args[1:])
	case "setup":
		return runSetup(args[1:])
	case "login":
		return runLogin(args[1:])
	case "project", "projects":
		return runProject(args[1:])
	case "issue", "issues":
		return runIssue(args[1:])
	case "search":
		return runSearch(args[1:])
	case "inbox":
		return runInbox(args[1:])
	case "label", "labels":
		return runLabel(args[1:])
	case "cycle", "cycles":
		return runCycle(args[1:])
	case "user", "users":
		return runUsers(args[1:])
	case "mcp":
		return runMCP(args[1:])
	case "backup":
		return runBackup(args[1:])
	case "uploads":
		return runUploads(args[1:])
	case "agent":
		return runAgent(args[1:])
	case "import":
		return runImport(args[1:])
	case "version", "-v", "--version":
		fmt.Fprintf(stdout, "velo %s\n", version.Version)
		return nil
	case "help", "-h", "--help":
		printUsage()
		return nil
	default:
		printUsage()
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func printUsage() {
	fmt.Fprint(stdout, `Velo — Zero-bloat, local-first issue tracker for developers & AI agents

Usage:
  velo serve [--addr :8080] [--data ./data]     Start Web UI, REST API & SSE server
             [--github-secret ...]              Enable GitHub webhook at /api/webhooks/github
             [--trust-proxy]                    Behind a reverse proxy (HTTPS cookie, client IPs)
  velo setup --email <E> --name <N> [--url ...] Make a new server's first admin and an API token, without a browser
                                                (password from VELO_PASSWORD or --password-stdin)
  velo login --token <velo_...> [--url ...]     Save API token & server URL to ~/.config/velo/config.json
  velo login --email <E> [--url ...]            Sign in with a password and save a new API token
  velo project list                             List projects
  velo project create <KEY> <NAME> [--desc ...] Create a new project
  velo project show <KEY>                       Show states, labels and cycles
  velo project export <KEY> [--format json]     Print project as Markdown (default) or JSON
  velo project import <FILE.json>               Create a project from a JSON export
  velo issue list [--project KEY] [--state ...] List issues (also --assignee, --cycle, --label, --parent, --priority)
  velo issue list --q 'assignee:me is:open bug' Filter with the query syntax (see velo search)
  velo issue show <KEY-N>                       Show issue details, sub-issues, comments & activity
  velo issue create --project KEY --title ...   Create a new issue (--parent for a sub-issue, --start/--due YYYY-MM-DD)
  velo issue update <KEY-N> [--state ...]       Update state, priority, title, desc, assignee, cycle, start, due, parent, labels
  velo issue next [--project KEY] [--label L]   Show the next unstarted, unassigned, unblocked issue
  velo issue claim <KEY-N>                      Assign to yourself and move to In Progress
  velo issue check <KEY-N> <ITEM> [--uncheck]   Tick a "- [ ]" item in the description (or --index N)
  velo issue delete <KEY-N>                     Delete an issue
  velo issue link <KEY-N> blocks <KEY-M>        Link issues (blocks, blocked_by, relates, duplicates, duplicated_by)
  velo issue unlink <KEY-N> <KEY-M>             Remove links between two issues
  velo issue comment <KEY-N> <BODY>             Add Markdown comment to an issue
  velo label create --project KEY <NAME>        Create a label [--color #hex]
  velo cycle create --project KEY <NAME>        Create a cycle [--start, --end, --status]
  velo cycle update --project KEY <NAME|ID>     Change only the given --name, --desc, --start, --end, --status
  velo user list                                List users (emails work as --assignee; so does "me")
  velo inbox [--all] [--json]                   Your unread notifications (--all: read ones too)
  velo search <QUERY>                           Search: text plus assignee: state: label: priority: cycle:
                                                project: parent: is:open|closed|blocked|unblocked has:/no:parent
  velo mcp [--url ...] [--token ...]            Start MCP server over stdio for AI coding agents
                                                --allow-delete also offers delete_issue (permanent)
  velo backup [--data ./data] <FILE.db>         Copy the database safely, even while serving
  velo uploads prune [--data ./data] [--apply]  List (or with --apply, delete) uploads nothing uses
  velo agent --cmd '<command>' [--label agent]  Run a local coding agent on issues labeled for it
  velo import github <OWNER/REPO> --project KEY Import a GitHub repository's issues [--map-user LOGIN=EMAIL] [--dry-run]
  velo import jira <EXPORT.csv> --project KEY   Import a Jira CSV export [--map-user NAME=EMAIL] [--state-map STATUS=STATE]
  velo import linear <EXPORT.csv> --project KEY Import a Linear CSV export [--map-user NAME=EMAIL]
  velo import file <BATCH.json> --project KEY   Import issues in the API's batch format [--dry-run]; reruns skip what exists
  velo version                                  Print version

  Add --json to project list/show, issue list/show/create/update/next/claim/check/comment,
  search, user list or inbox to print the API's answer as JSON (for scripts and agents).
`)
}

func runServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	addr := fs.String("addr", ":8080", "HTTP listen address (e.g. :8080 or 127.0.0.1:8080)")
	dataDir := fs.String("data", "./data", "Directory for SQLite database and uploads")
	ghSecret := fs.String("github-secret", os.Getenv("VELO_GITHUB_WEBHOOK_SECRET"), "Secret for GitHub webhooks at /api/webhooks/github (disabled if empty)")
	envTrust, _ := strconv.ParseBool(os.Getenv("VELO_TRUST_PROXY"))
	trustProxy := fs.Bool("trust-proxy", envTrust, "Behind a reverse proxy: believe X-Forwarded-Proto (Secure cookie) and X-Forwarded-For (login throttling); also VELO_TRUST_PROXY=1 or true")
	if err := fs.Parse(args); err != nil {
		return err
	}

	// One server per data directory: a second would split live updates and
	// login throttling with the first.
	lock, err := db.LockDataDir(*dataDir)
	if err != nil {
		return err
	}
	defer lock.Close()

	dbPath := filepath.Join(*dataDir, "velo.db")
	st, err := db.Open(dbPath)
	if err != nil {
		return err
	}
	defer st.Close()

	distFS, err := web.DistFS()
	if err != nil {
		return err
	}
	srv, err := server.New(st, *dataDir, distFS)
	if err != nil {
		return err
	}
	srv.GitHubWebhookSecret = *ghSecret
	srv.TrustProxy = *trustProxy

	httpSrv := newHTTPServer(*addr, srv)

	displayURL := *addr
	if strings.HasPrefix(displayURL, ":") {
		displayURL = "http://localhost" + displayURL
	} else if !strings.HasPrefix(displayURL, "http") {
		displayURL = "http://" + displayURL
	}

	fmt.Fprintf(stdout, "⚡ Velo %s running at %s\n", version.Version, displayURL)
	fmt.Fprintf(stdout, "   Data directory : %s\n", *dataDir)
	fmt.Fprintf(stdout, "   MCP command    : velo mcp\n")
	if *ghSecret != "" {
		fmt.Fprintf(stdout, "   GitHub webhook : %s/api/webhooks/github\n", displayURL)
	}

	errCh := make(chan error, 1)
	go func() {
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

	select {
	case err := <-errCh:
		return err
	case <-sigCh:
		fmt.Fprintln(stdout, "\nShutting down Velo...")
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return httpSrv.Shutdown(ctx)
	}
}

// newHTTPServer wraps srv for velo serve. Shutdown ends the event streams,
// which never finish on their own, and the outgoing webhook deliveries.
func newHTTPServer(addr string, srv *server.Server) *http.Server {
	h := &http.Server{
		Addr:              addr,
		Handler:           srv,
		ReadHeaderTimeout: 10 * time.Second,
	}
	h.RegisterOnShutdown(srv.Close)
	return h
}

func runLogin(args []string) error {
	fs := flag.NewFlagSet("login", flag.ContinueOnError)
	u := fs.String("url", "http://127.0.0.1:8080", "Velo server URL")
	tok := fs.String("token", "", "Personal API token (velo_...)")
	email := fs.String("email", "", "Sign in with this email and make a token (password from VELO_PASSWORD or --password-stdin)")
	pwStdin := fs.Bool("password-stdin", false, "Read the password from the first line of stdin (pipe it in: typed text is not hidden)")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	switch {
	case strings.TrimSpace(*email) != "" && strings.TrimSpace(*tok) != "":
		return fmt.Errorf("give --token or --email, not both")
	case strings.TrimSpace(*email) != "":
		pw, err := readPassword(*pwStdin)
		if err != nil {
			return err
		}
		c := client.New(strings.TrimSpace(*u), "")
		who, session, err := c.Login(strings.TrimSpace(*email), pw)
		if err != nil {
			return reachErr(*u, err)
		}
		return saveNewToken(strings.TrimSpace(*u), session, func(path string) {
			fmt.Fprintf(stdout, "Logged in to %s as %s <%s> with a new API token; saved to %s\n", strings.TrimSpace(*u), who.Name, who.Email, path)
		})
	case strings.TrimSpace(*tok) == "":
		return fmt.Errorf("give --token <velo_...> (make one in the web UI under Settings → API & MCP) or --email to sign in with a password")
	}
	cfg := client.Config{URL: strings.TrimSpace(*u), Token: strings.TrimSpace(*tok)}
	// Check the token before saving it, so a typo is caught now rather than
	// by the next command.
	who, err := client.New(cfg.URL, cfg.Token).Whoami()
	var ae *client.APIError
	if errors.As(err, &ae) || (err != nil && strings.HasPrefix(err.Error(), "decode response")) {
		// Reached, but not a Velo answer: a wrong --url, or a proxy.
		return fmt.Errorf("the server at %s did not answer as velo serve does (%v), so the token was not saved: is --url its address?", cfg.URL, err)
	}
	if err != nil {
		return fmt.Errorf("could not reach %s, so the token was not saved: %w (is velo serve running there? give its address with --url)", cfg.URL, err)
	}
	if who == nil {
		return fmt.Errorf("the server at %s does not accept this token, so it was not saved: make one in the web UI under Settings → API & MCP", cfg.URL)
	}
	if err := client.SaveConfig(cfg); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Logged in to %s as %s <%s>; saved to %s\n", cfg.URL, who.Name, who.Email, client.ConfigPath())
	return nil
}

// runSetup makes the first admin of a new server and an API token for it,
// without a browser, and saves the token as velo login does.
func runSetup(args []string) error {
	fs := flag.NewFlagSet("setup", flag.ContinueOnError)
	u := fs.String("url", "http://127.0.0.1:8080", "Velo server URL")
	email := fs.String("email", "", "The admin's email")
	name := fs.String("name", "", "The admin's name")
	pwStdin := fs.Bool("password-stdin", false, "Read the password from the first line of stdin (pipe it in: typed text is not hidden)")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if strings.TrimSpace(*email) == "" || strings.TrimSpace(*name) == "" {
		return fmt.Errorf("usage: velo setup --url <URL> --email <EMAIL> --name <NAME> (password from VELO_PASSWORD or --password-stdin)")
	}
	pw, err := readPassword(*pwStdin)
	if err != nil {
		return err
	}
	url := strings.TrimSpace(*u)
	who, session, err := client.New(url, "").Setup(strings.TrimSpace(*email), strings.TrimSpace(*name), pw)
	var ae *client.APIError
	if errors.As(err, &ae) && ae.Status == http.StatusConflict {
		return fmt.Errorf("the server at %s already has its admin; get a token with: velo login --url %s --email <EMAIL>", url, url)
	}
	if err != nil {
		return reachErr(url, err)
	}
	return saveNewToken(url, session, func(path string) {
		fmt.Fprintf(stdout, "Set up %s: admin %s <%s>, with an API token saved to %s\n", url, who.Name, who.Email, path)
	})
}

// readPassword takes the password from the first line of stdin, or from
// VELO_PASSWORD; never from a flag, which shell history and ps keep.
func readPassword(fromStdin bool) (string, error) {
	var pw string
	if fromStdin {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		pw = strings.TrimRight(line, "\r\n")
	} else {
		pw = strings.TrimRight(os.Getenv("VELO_PASSWORD"), "\r\n") // as from a file
	}
	if pw == "" {
		return "", fmt.Errorf("no password: set VELO_PASSWORD, or pipe it in with --password-stdin (a flag would leave it in shell history)")
	}
	return pw, nil
}

// reachErr says whether the server could not be reached or refused.
func reachErr(url string, err error) error {
	var ae *client.APIError
	if errors.As(err, &ae) {
		return fmt.Errorf("the server at %s refused: %w", url, err)
	}
	if strings.HasPrefix(err.Error(), "decode response") {
		return fmt.Errorf("the server at %s did not answer as velo serve does (%v): is --url its address?", url, err)
	}
	return fmt.Errorf("could not reach %s: %w (is velo serve running there? give its address with --url)", url, err)
}

// saveNewToken makes an API token with the session, ends the session, and
// saves the token; done prints what happened, given the config path.
func saveNewToken(url, session string, done func(path string)) error {
	sc := client.New(url, session)
	defer func() {
		if err := sc.Logout(); err != nil {
			fmt.Fprintf(Stderr, "could not end the sign-in session used to make the token (%v); it expires by itself in 30 days\n", err)
		}
	}()
	name := "velo CLI"
	if host, err := os.Hostname(); err == nil && host != "" {
		name += " on " + host // so tokens from several machines tell apart in Settings
	}
	tok, id, err := sc.CreateToken(name)
	if err != nil {
		return reachErr(url, err)
	}
	if err := client.SaveConfig(client.Config{URL: url, Token: tok}); err != nil {
		// Nobody would have the token's value: take it back.
		if derr := sc.DeleteToken(id); derr != nil {
			return fmt.Errorf("%w (and the unsaved token %q could not be revoked: delete it under Settings → API & MCP)", err, name)
		}
		return err
	}
	done(client.ConfigPath())
	return nil
}

func newAPIClient(flagURL, flagToken string) *client.Client {
	cfg := client.LoadConfig(flagURL, flagToken)
	return client.New(cfg.URL, cfg.Token)
}

func runProject(args []string) error {
	if len(args) == 0 || args[0] == "list" {
		fs := flag.NewFlagSet("project list", flag.ContinueOnError)
		u := fs.String("url", "", "Velo server URL")
		tok := fs.String("token", "", "API token")
		asJSON := fs.Bool("json", false, "Output raw JSON")
		subArgs := args
		if len(args) > 0 && args[0] == "list" {
			subArgs = args[1:]
		}
		if err := parseFlags(fs, subArgs); err != nil {
			return err
		}
		projects, err := newAPIClient(*u, *tok).ListProjects()
		if err != nil {
			return err
		}
		if *asJSON {
			b, _ := json.MarshalIndent(projects, "", "  ")
			fmt.Println(string(b))
			return nil
		}
		tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "KEY\tNAME\tOPEN\tTOTAL")
		for _, p := range projects {
			fmt.Fprintf(tw, "%s\t%s\t%d\t%d\n", p.Key, cell(p.Name), p.OpenIssueCount, p.IssueCount)
		}
		return tw.Flush()
	}

	if args[0] == "create" {
		fs := flag.NewFlagSet("project create", flag.ContinueOnError)
		desc := fs.String("desc", "", "Project description")
		u := fs.String("url", "", "Velo server URL")
		tok := fs.String("token", "", "API token")
		// Support positional KEY NAME before or after flags
		var pos []string
		var flagPart []string
		for i := 1; i < len(args); i++ {
			if strings.HasPrefix(args[i], "-") {
				flagPart = append(flagPart, args[i:]...)
				break
			}
			pos = append(pos, args[i])
		}
		if err := fs.Parse(flagPart); err != nil {
			return err
		}
		pos = append(pos, fs.Args()...)
		if len(pos) < 2 {
			return fmt.Errorf("usage: velo project create <KEY> <NAME> [--desc ...]")
		}
		p, err := newAPIClient(*u, *tok).CreateProject(pos[0], pos[1], *desc)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Created project %s (%s)\n", p.Name, p.Key)
		return nil
	}
	switch args[0] {
	case "show":
		if len(args) < 2 {
			return fmt.Errorf("usage: velo project show <KEY>")
		}
		if err := positional(args, 1, "velo project show <KEY> [--json]"); err != nil {
			return err
		}
		fs := flag.NewFlagSet("project show", flag.ContinueOnError)
		asJSON := fs.Bool("json", false, "Output raw JSON")
		u := fs.String("url", "", "Velo server URL")
		tok := fs.String("token", "", "API token")
		if err := parseFlags(fs, args[2:]); err != nil {
			return err
		}
		b, err := newAPIClient(*u, *tok).GetProject(args[1])
		if err != nil {
			return notFound(err, "project "+args[1], "velo project list shows the projects")
		}
		if *asJSON {
			return printJSON(b)
		}
		fmt.Fprintf(stdout, "%s — %s\n", b.Project.Key, b.Project.Name)
		if b.Project.Description != "" {
			fmt.Fprintln(stdout, b.Project.Description)
		}
		fmt.Fprintln(stdout, "\nStates:")
		for _, st := range b.States {
			fmt.Fprintf(stdout, "  %s (%s)\n", st.Name, st.Category)
		}
		fmt.Fprintln(stdout, "\nLabels:")
		for _, lb := range b.Labels {
			fmt.Fprintf(stdout, "  %s %s\n", lb.Name, lb.Color)
		}
		fmt.Fprintln(stdout, "\nCycles:")
		for _, cy := range b.Cycles {
			fmt.Fprintf(stdout, "  %s [%s] %s → %s\n", cy.Name, cy.Status, valueOrDash(cy.StartDate), valueOrDash(cy.EndDate))
		}
		return nil

	case "export":
		if len(args) < 2 {
			return fmt.Errorf("usage: velo project export <KEY> [--format markdown|json]")
		}
		if err := positional(args, 1, "velo project export <KEY> [--format markdown|json]"); err != nil {
			return err
		}
		fs := flag.NewFlagSet("project export", flag.ContinueOnError)
		format := fs.String("format", "markdown", "markdown or json")
		u := fs.String("url", "", "Velo server URL")
		tok := fs.String("token", "", "API token")
		if err := parseFlags(fs, args[2:]); err != nil {
			return err
		}
		out, err := newAPIClient(*u, *tok).ExportProject(args[1], *format)
		if err != nil {
			return notFound(err, "project "+args[1], "velo project list shows the projects")
		}
		_, err = os.Stdout.Write(out)
		return err

	case "import":
		if len(args) < 2 {
			return fmt.Errorf("usage: velo project import <FILE.json>")
		}
		fs := flag.NewFlagSet("project import", flag.ContinueOnError)
		u := fs.String("url", "", "Velo server URL")
		tok := fs.String("token", "", "API token")
		if err := parseFlags(fs, args[2:]); err != nil {
			return err
		}
		data, err := os.ReadFile(args[1])
		if err != nil {
			return err
		}
		p, err := newAPIClient(*u, *tok).ImportProject(data)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Imported project %s (%s)\n", p.Name, p.Key)
		for _, u := range p.Unassigned {
			fmt.Fprintf(stdout, "Left unassigned (no enabled user has that email): %s\n", u)
		}
		return nil
	}
	return fmt.Errorf("unknown project subcommand %q", args[0])
}

func priorityName(p int) string {
	switch p {
	case 4:
		return "Urgent"
	case 3:
		return "High"
	case 2:
		return "Medium"
	case 1:
		return "Low"
	default:
		return "None"
	}
}

func runIssue(args []string) error {
	if len(args) == 0 || args[0] == "list" {
		return runIssueList(args)
	}
	switch args[0] {
	case "show", "get":
		return runIssueShow(args)
	case "create":
		return runIssueCreate(args)
	case "update":
		return runIssueUpdate(args)
	case "next":
		return runIssueNext(args)
	case "claim":
		return runIssueClaim(args)
	case "check":
		return runIssueCheck(args)
	case "link":
		return runIssueLink(args)
	case "unlink":
		return runIssueUnlink(args)
	case "delete":
		return runIssueDelete(args)
	case "comment":
		return runIssueComment(args)
	}
	return fmt.Errorf("unknown issue subcommand %q", args[0])
}

func runIssueList(args []string) error {
	fs := flag.NewFlagSet("issue list", flag.ContinueOnError)
	project := fs.String("project", "", "Filter by project key (e.g. DEV)")
	state := fs.String("state", "", "Filter by state name")
	category := fs.String("category", "", "Filter by category")
	q := fs.String("q", "", "Query: filters such as assignee:me is:open label:bug priority:>=3, plus search text")
	fs.StringVar(q, "query", "", "Same as --q")
	assignee := fs.String("assignee", "", "Assignee email, \"me\" or \"none\"")
	cycle := fs.String("cycle", "", "Cycle name or \"none\"")
	label := fs.String("label", "", "Label name")
	parent := fs.String("parent", "", "Parent identifier (sub-issues) or \"root\"")
	unblocked := fs.Bool("unblocked", false, "Only issues not blocked by unfinished issues")
	prio := fs.Int("priority", -1, "Priority 0..4")
	limit := fs.Int("limit", 50, "Max results")
	asJSON := fs.Bool("json", false, "Output raw JSON")
	u := fs.String("url", "", "Velo server URL")
	tok := fs.String("token", "", "API token")
	subArgs := args
	if len(args) > 0 && args[0] == "list" {
		subArgs = args[1:]
	}
	if err := parseFlags(fs, subArgs); err != nil {
		return err
	}
	var prioFilter *int
	if *prio != -1 { // -1 is "not given"; any other value goes to the server, which refuses one outside 0..4
		prioFilter = prio
	}
	issues, err := newAPIClient(*u, *tok).ListIssues(client.IssueQuery{
		Project: *project, State: *state, Category: *category, Query: *q,
		Assignee: *assignee, Cycle: *cycle, Label: *label, Parent: *parent,
		Priority: prioFilter, Limit: *limit, Unblocked: *unblocked,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		b, _ := json.MarshalIndent(issues, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tSTATE\tPRIORITY\tASSIGNEE\tTITLE")
	for _, it := range issues {
		assignee := it.AssigneeName
		if assignee == "" {
			assignee = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", it.Identifier, cell(it.StateName), priorityName(it.Priority), cell(assignee), cell(it.Title))
	}
	return tw.Flush()
}

func runIssueShow(args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("usage: velo issue show <KEY-N>")
	}
	if err := positional(args, 1, "velo issue show <KEY-N> [--json]"); err != nil {
		return err
	}
	ref := args[1]
	fs := flag.NewFlagSet("issue show", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "Output raw JSON")
	u := fs.String("url", "", "Velo server URL")
	tok := fs.String("token", "", "API token")
	if err := parseFlags(fs, args[2:]); err != nil {
		return err
	}
	d, err := newAPIClient(*u, *tok).GetIssueDetail(ref)
	if err != nil {
		return issueNotFound(err, ref)
	}
	if *asJSON {
		b, _ := json.MarshalIndent(d, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	it := d.Issue
	fmt.Fprintf(stdout, "%s — %s\n", it.Identifier, it.Title)
	fmt.Fprintf(stdout, "State: %s | Priority: %s | Assignee: %s\n", it.StateName, priorityName(it.Priority), valueOrDash(it.AssigneeName))
	if it.StartDate != "" {
		fmt.Fprintf(stdout, "Start: %s\n", it.StartDate)
	}
	if it.DueDate != "" {
		fmt.Fprintf(stdout, "Due: %s\n", it.DueDate)
	}
	if it.Description != "" {
		fmt.Fprintf(stdout, "\n%s\n", it.Description)
	}
	if it.BlockedByCount > 0 {
		fmt.Fprintf(stdout, "Blocked by %d unfinished issue(s)\n", it.BlockedByCount)
	}
	if len(it.Links) > 0 {
		fmt.Fprintln(stdout, "\nLinks:")
		for _, l := range it.Links {
			fmt.Fprintf(stdout, "  %s %s [%s] %s\n", strings.ReplaceAll(l.Kind, "_", " "), l.Issue.Identifier, l.Issue.StateName, l.Issue.Title)
		}
	}
	if len(it.SubIssues) > 0 {
		fmt.Fprintln(stdout, "\nSub-issues:")
		for _, sub := range it.SubIssues {
			fmt.Fprintf(stdout, "  - [%s] %s: %s\n", sub.StateName, sub.Identifier, sub.Title)
		}
	}
	if len(d.Comments) > 0 {
		fmt.Fprintln(stdout, "\nComments:")
		for _, cm := range d.Comments {
			fmt.Fprintf(stdout, "  @%s%s (%s): %s\n", cm.AuthorName, viaSuffix(cm.Via), cm.CreatedAt.Format("2006-01-02 15:04"), cm.Body)
		}
	}
	if len(d.Activities) > 0 {
		fmt.Fprintln(stdout, "\nActivity:")
		for _, a := range d.Activities {
			line := a.Action
			switch {
			case a.Field == "checklist":
				line = a.NewValue
			case a.Field == "link" && a.NewValue != "":
				line = "linked: " + strings.ReplaceAll(a.NewValue, "_", " ")
			case a.Field == "link" && strings.Contains(a.OldValue, " "):
				line = "unlinked: " + strings.ReplaceAll(a.OldValue, "_", " ")
			case a.Field == "link":
				line = "removed the link to " + a.OldValue
			case a.Field == "description":
				line = "edited the description"
			case a.Field != "":
				line = fmt.Sprintf("%s: %s → %s", a.Field, valueOrDash(a.OldValue), valueOrDash(a.NewValue))
			}
			fmt.Fprintf(stdout, "  %s @%s%s %s\n", a.CreatedAt.Format("2006-01-02 15:04"), a.ActorName, viaSuffix(a.Via), line)
		}
	}
	return nil
}

func runIssueCreate(args []string) error {
	fs := flag.NewFlagSet("issue create", flag.ContinueOnError)
	project := fs.String("project", "", "Project key (required)")
	title := fs.String("title", "", "Issue title (required)")
	desc := fs.String("desc", "", "Markdown description")
	state := fs.String("state", "", "Initial workflow state")
	prio := fs.Int("priority", 0, "Priority 0..4")
	parent := fs.String("parent", "", "Parent issue identifier")
	label := fs.String("label", "", "Comma-separated labels")
	assignee := fs.String("assignee", "", "Assignee email or \"me\"")
	cycle := fs.String("cycle", "", "Cycle name")
	start := fs.String("start", "", "Start date YYYY-MM-DD (no later than --due)")
	due := fs.String("due", "", "Due date YYYY-MM-DD")
	asJSON := fs.Bool("json", false, "Print the API's answer as JSON")
	u := fs.String("url", "", "Velo server URL")
	tok := fs.String("token", "", "API token")
	if err := parseFlags(fs, args[1:]); err != nil {
		return err
	}
	labels := splitList(*label)
	c := newAPIClient(*u, *tok)
	iss, err := c.CreateIssue(db.CreateIssueInput{
		ProjectRef:  *project,
		ParentRef:   *parent,
		Title:       *title,
		Description: *desc,
		StateID:     *state,
		Priority:    *prio,
		AssigneeID:  *assignee,
		CycleID:     *cycle,
		StartDate:   *start,
		DueDate:     *due,
		LabelIDs:    labels,
	})
	if err != nil {
		return badState(c, err, *project, *state)
	}
	if *asJSON {
		return printJSON(iss)
	}
	fmt.Fprintf(stdout, "Created %s: %s [%s]\n", iss.Identifier, iss.Title, iss.StateName)
	return nil
}

func runIssueUpdate(args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("usage: velo issue update <KEY-N> [--state ...] [--priority ...] [--title ...] [--desc ...] [--assignee ...] [--cycle ...] [--start ...] [--due ...] [--parent ...] [--label ...]")
	}
	if err := positional(args, 1, "velo issue update <KEY-N> [--state ...] ..."); err != nil {
		return err
	}
	ref := args[1]
	fs := flag.NewFlagSet("issue update", flag.ContinueOnError)
	state := fs.String("state", "", "New state name")
	title := fs.String("title", "", "New title")
	desc := fs.String("desc", "", "New description")
	prio := fs.Int("priority", 0, "New priority 0..4")
	assignee := fs.String("assignee", "", "Assignee email or \"me\"; empty to unassign")
	cycle := fs.String("cycle", "", "Cycle name; empty to clear")
	start := fs.String("start", "", "Start date YYYY-MM-DD; empty to clear")
	due := fs.String("due", "", "Due date YYYY-MM-DD; empty to clear")
	parent := fs.String("parent", "", "Parent identifier; empty to make top-level")
	label := fs.String("label", "", "Comma-separated labels (replaces current); empty to clear")
	asJSON := fs.Bool("json", false, "Print the API's answer as JSON")
	u := fs.String("url", "", "Velo server URL")
	tok := fs.String("token", "", "API token")
	if err := parseFlags(fs, args[2:]); err != nil {
		return err
	}
	// Only flags given on the command line change the issue, so --assignee "" can clear a field.
	var patch db.UpdateIssueInput
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "state":
			patch.StateID = state
		case "title":
			patch.Title = title
		case "desc":
			patch.Description = desc
		case "priority":
			patch.Priority = prio
		case "assignee":
			patch.AssigneeID = assignee
		case "cycle":
			patch.CycleID = cycle
		case "start":
			patch.StartDate = start
		case "due":
			patch.DueDate = due
		case "parent":
			patch.ParentID = parent
		case "label":
			labels := splitList(*label)
			patch.LabelIDs = &labels
		}
	})
	c := newAPIClient(*u, *tok)
	iss, err := c.UpdateIssue(ref, patch)
	if err != nil {
		if patch.StateID != nil {
			if d, derr := c.GetIssueDetail(ref); derr == nil {
				return badState(c, err, d.Issue.ProjectKey, *state)
			}
		}
		return issueNotFound(err, ref)
	}
	if *asJSON {
		return printJSON(iss)
	}
	fmt.Fprintf(stdout, "Updated %s -> State: %s | Priority: %s | Assignee: %s\n", iss.Identifier, iss.StateName, priorityName(iss.Priority), valueOrDash(iss.AssigneeName))
	return nil
}

func runIssueNext(args []string) error {
	fs := flag.NewFlagSet("issue next", flag.ContinueOnError)
	project := fs.String("project", "", "Project key")
	label := fs.String("label", "", "Label name, e.g. agent")
	asJSON := fs.Bool("json", false, "Print the API's answer as JSON")
	u := fs.String("url", "", "Velo server URL")
	tok := fs.String("token", "", "API token")
	if err := parseFlags(fs, args[1:]); err != nil {
		return err
	}
	iss, err := newAPIClient(*u, *tok).NextIssue(*project, *label)
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(iss) // null when nothing is waiting
	}
	if iss == nil {
		fmt.Fprintln(stdout, "No issue is waiting.")
		return nil
	}
	fmt.Fprintf(stdout, "%s [%s, %s] %s\n", iss.Identifier, iss.StateName, priorityName(iss.Priority), iss.Title)
	return nil
}

func runIssueClaim(args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("usage: velo issue claim <KEY-N>")
	}
	if err := positional(args, 1, "velo issue claim <KEY-N>"); err != nil {
		return err
	}
	fs := flag.NewFlagSet("issue claim", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "Print the API's answer as JSON")
	u := fs.String("url", "", "Velo server URL")
	tok := fs.String("token", "", "API token")
	if err := parseFlags(fs, args[2:]); err != nil {
		return err
	}
	iss, err := newAPIClient(*u, *tok).ClaimIssue(args[1])
	if err != nil {
		return issueNotFound(err, args[1])
	}
	if *asJSON {
		return printJSON(iss)
	}
	fmt.Fprintf(stdout, "Claimed %s -> %s, assigned to %s\n", iss.Identifier, iss.StateName, iss.AssigneeName)
	return nil
}

func runIssueCheck(args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("usage: velo issue check <KEY-N> [ITEM TEXT] [--index N] [--uncheck]")
	}
	if err := positional(args, 1, "velo issue check <KEY-N> [ITEM TEXT] [--index N] [--uncheck]"); err != nil {
		return err
	}
	fs := flag.NewFlagSet("issue check", flag.ContinueOnError)
	index := fs.Int("index", 0, "1-based item position instead of text")
	uncheck := fs.Bool("uncheck", false, "Untick instead of tick")
	asJSON := fs.Bool("json", false, "Print the API's answer as JSON")
	u := fs.String("url", "", "Velo server URL")
	tok := fs.String("token", "", "API token")
	item, err := parseWithName(fs, args[2:])
	if err != nil {
		return err
	}
	iss, err := newAPIClient(*u, *tok).CheckItem(args[1], item, *index, "", !*uncheck)
	if err != nil {
		return issueNotFound(err, args[1])
	}
	if *asJSON {
		return printJSON(iss)
	}
	fmt.Fprintln(stdout, iss.Description)
	return nil
}

func runIssueLink(args []string) error {
	if len(args) < 4 {
		return fmt.Errorf("usage: velo issue link <KEY-N> <blocks|blocked_by|relates|duplicates|duplicated_by> <KEY-M>")
	}
	if err := positional(args, 3, "velo issue link <KEY-N> <KIND> <KEY-M>"); err != nil {
		return err
	}
	fs := flag.NewFlagSet("issue link", flag.ContinueOnError)
	u := fs.String("url", "", "Velo server URL")
	tok := fs.String("token", "", "API token")
	if err := parseFlags(fs, args[4:]); err != nil {
		return err
	}
	if _, err := newAPIClient(*u, *tok).LinkIssues(args[1], args[2], args[3]); err != nil {
		return notFound(err, "issue "+args[1]+" or "+args[3], findIssue)
	}
	fmt.Fprintf(stdout, "Linked: %s %s %s\n", args[1], args[2], args[3])
	return nil
}

func runIssueUnlink(args []string) error {
	if len(args) < 3 {
		return fmt.Errorf("usage: velo issue unlink <KEY-N> <KEY-M>")
	}
	if err := positional(args, 2, "velo issue unlink <KEY-N> <KEY-M>"); err != nil {
		return err
	}
	fs := flag.NewFlagSet("issue unlink", flag.ContinueOnError)
	u := fs.String("url", "", "Velo server URL")
	tok := fs.String("token", "", "API token")
	if err := parseFlags(fs, args[3:]); err != nil {
		return err
	}
	if _, err := newAPIClient(*u, *tok).UnlinkIssues(args[1], args[2]); err != nil {
		return notFound(err, "issue "+args[1]+" or "+args[2], findIssue)
	}
	fmt.Fprintf(stdout, "Unlinked %s and %s\n", args[1], args[2])
	return nil
}

func runIssueDelete(args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("usage: velo issue delete <KEY-N>")
	}
	if err := positional(args, 1, "velo issue delete <KEY-N>"); err != nil {
		return err
	}
	fs := flag.NewFlagSet("issue delete", flag.ContinueOnError)
	u := fs.String("url", "", "Velo server URL")
	tok := fs.String("token", "", "API token")
	if err := parseFlags(fs, args[2:]); err != nil {
		return err
	}
	if err := newAPIClient(*u, *tok).DeleteIssue(args[1]); err != nil {
		return issueNotFound(err, args[1])
	}
	fmt.Fprintf(stdout, "Deleted %s\n", args[1])
	return nil
}

func runIssueComment(args []string) error {
	if len(args) < 3 {
		return fmt.Errorf("usage: velo issue comment <KEY-N> <BODY>")
	}
	if err := positional(args, 1, "velo issue comment <KEY-N> <BODY>"); err != nil {
		return err
	}
	ref := args[1]
	body := args[2]
	fs := flag.NewFlagSet("issue comment", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "Print the API's answer as JSON")
	u := fs.String("url", "", "Velo server URL")
	tok := fs.String("token", "", "API token")
	// One of comment's own flags where the body belongs is a mistake; other
	// text that starts with "-" (a Markdown list) is a body.
	if ownFlag(fs, body) {
		return fmt.Errorf("%q is a flag where the comment body belongs: put the body right after the issue, then the flags (velo issue comment <KEY-N> <BODY> [--json])", body)
	}
	if err := parseFlags(fs, args[3:]); err != nil {
		return err
	}
	cm, err := newAPIClient(*u, *tok).AddComment(ref, body)
	if err != nil {
		return issueNotFound(err, ref)
	}
	if *asJSON {
		return printJSON(cm)
	}
	fmt.Fprintf(stdout, "Added comment on %s by %s\n", ref, cm.AuthorName)
	return nil
}

func runSearch(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: velo search <QUERY>")
	}
	query := args[0]
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "Print the API's answer as JSON")
	u := fs.String("url", "", "Velo server URL")
	tok := fs.String("token", "", "API token")
	// One of search's own flags where the query belongs is a mistake; other
	// text that starts with "-" is a query.
	if ownFlag(fs, query) {
		return fmt.Errorf("%q is a flag where the query belongs: put the query first, then the flags (velo search <QUERY> [--json])", query)
	}
	if err := parseFlags(fs, args[1:]); err != nil {
		return err
	}
	hits, err := newAPIClient(*u, *tok).SearchIssues(query, 20)
	if err != nil {
		return err
	}
	if *asJSON {
		if hits == nil {
			hits = []db.Issue{} // [] rather than null
		}
		return printJSON(hits)
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tSTATE\tPRIORITY\tTITLE")
	for _, it := range hits {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", it.Identifier, cell(it.StateName), priorityName(it.Priority), cell(it.Title))
	}
	return tw.Flush()
}

var inboxVerbs = map[string]string{"comment": "commented", "state": "changed state", "assigned": "changed assignee"}

// runInbox prints the token user's notifications (#7); it marks nothing read.
func runInbox(args []string) error {
	fs := flag.NewFlagSet("inbox", flag.ContinueOnError)
	u := fs.String("url", "", "Velo server URL")
	tok := fs.String("token", "", "API token")
	all := fs.Bool("all", false, "Include read notifications")
	asJSON := fs.Bool("json", false, "Print JSON")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	list, err := newAPIClient(*u, *tok).ListNotifications(!*all, 0)
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(list)
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "WHEN\tISSUE\tWHO\tWHAT\tTITLE")
	for _, n := range list.Notifications {
		what := inboxVerbs[n.Kind]
		if what == "" {
			what = n.Kind
		}
		if n.ReadAt == nil {
			what += " *"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", n.CreatedAt.Local().Format("2006-01-02 15:04"), n.Identifier, cell(n.ActorName), cell(what), cell(n.Title))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "%d unread\n", list.UnreadCount)
	return nil
}

func runMCP(args []string) error {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	u := fs.String("url", "", "Velo server URL")
	tok := fs.String("token", "", "API token")
	allowDelete := fs.Bool("allow-delete", false, "Offer the delete_issue tool (permanent deletion)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg := client.LoadConfig(*u, *tok)
	if cfg.Token == "" {
		// Still start: a client may only list the tools. stdout is the
		// protocol, so the hint goes to stderr.
		fmt.Fprintln(Stderr, "velo mcp has no API token, so every tool call will be refused: run velo login --url <URL> --token <velo_...> once, pass --token, or set VELO_TOKEN (make a token in the web UI under Settings → API & MCP)")
	}
	return mcp.ServeStdio(os.Stdin, os.Stdout, client.New(cfg.URL, cfg.Token), *allowDelete)
}

func valueOrDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

func splitList(csv string) []string {
	out := []string{}
	for _, part := range strings.Split(csv, ",") {
		if s := strings.TrimSpace(part); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func printJSON(v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(b))
	return nil
}

// parseWithName parses flags that may come before or after one positional NAME.
func parseWithName(fs *flag.FlagSet, args []string) (string, error) {
	var name string
	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			return "", err
		}
		rest := fs.Args()
		if len(rest) == 0 {
			break
		}
		if name != "" {
			return "", fmt.Errorf("unexpected argument %q", rest[0])
		}
		name, args = rest[0], rest[1:]
	}
	return name, nil
}

func runLabel(args []string) error {
	if len(args) == 0 || args[0] != "create" {
		return fmt.Errorf("usage: velo label create --project KEY <NAME> [--color #hex] (list labels with: velo project show KEY)")
	}
	fs := flag.NewFlagSet("label create", flag.ContinueOnError)
	project := fs.String("project", "", "Project key (required)")
	color := fs.String("color", "", "Hex color such as #ef4444")
	u := fs.String("url", "", "Velo server URL")
	tok := fs.String("token", "", "API token")
	name, err := parseWithName(fs, args[1:])
	if err != nil {
		return err
	}
	lb, err := newAPIClient(*u, *tok).CreateLabel(*project, name, *color)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Created label %s (%s)\n", lb.Name, lb.Color)
	return nil
}

func runCycle(args []string) error {
	if len(args) > 0 && args[0] == "update" {
		return runCycleUpdate(args[1:])
	}
	if len(args) == 0 || args[0] != "create" {
		return fmt.Errorf("usage: velo cycle create --project KEY <NAME> [--start YYYY-MM-DD] [--end YYYY-MM-DD] [--status active|upcoming|completed]\n       velo cycle update --project KEY <NAME|ID> [--name ...] [--desc ...] [--start ...] [--end ...] [--status ...]\n(list cycles with: velo project show KEY)")
	}
	fs := flag.NewFlagSet("cycle create", flag.ContinueOnError)
	project := fs.String("project", "", "Project key (required)")
	start := fs.String("start", "", "Start date YYYY-MM-DD")
	end := fs.String("end", "", "End date YYYY-MM-DD")
	status := fs.String("status", "", "active (default), upcoming or completed")
	u := fs.String("url", "", "Velo server URL")
	tok := fs.String("token", "", "API token")
	name, err := parseWithName(fs, args[1:])
	if err != nil {
		return err
	}
	cy, err := newAPIClient(*u, *tok).CreateCycle(*project, name, *start, *end, *status)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Created cycle %s [%s]\n", cy.Name, cy.Status)
	return nil
}

// runCycleUpdate changes only the flags given: `velo cycle update --project
// DEV "Sprint 1" --status completed` keeps the dates and description.
func runCycleUpdate(args []string) error {
	fs := flag.NewFlagSet("cycle update", flag.ContinueOnError)
	project := fs.String("project", "", "Project key (required)")
	name := fs.String("name", "", "New name")
	desc := fs.String("desc", "", "Description (empty clears it)")
	start := fs.String("start", "", "Start date YYYY-MM-DD (empty clears it)")
	end := fs.String("end", "", "End date YYYY-MM-DD (empty clears it)")
	status := fs.String("status", "", "upcoming, active or completed")
	u := fs.String("url", "", "Velo server URL")
	tok := fs.String("token", "", "API token")
	ref, err := parseWithName(fs, args)
	if err != nil {
		return err
	}
	if *project == "" || ref == "" {
		return fmt.Errorf("usage: velo cycle update --project KEY <NAME|ID> [--name ...] [--desc ...] [--start YYYY-MM-DD] [--end YYYY-MM-DD] [--status upcoming|active|completed]")
	}
	var patch db.UpdateCycleInput
	fields := map[string]**string{"name": &patch.Name, "desc": &patch.Description, "start": &patch.StartDate, "end": &patch.EndDate, "status": &patch.Status}
	values := map[string]*string{"name": name, "desc": desc, "start": start, "end": end, "status": status}
	fs.Visit(func(f *flag.Flag) {
		if field, ok := fields[f.Name]; ok {
			*field = values[f.Name]
		}
	})
	if patch == (db.UpdateCycleInput{}) {
		return fmt.Errorf("nothing to change: pass --name, --desc, --start, --end or --status")
	}
	api := newAPIClient(*u, *tok)
	cy, err := api.FindCycle(*project, ref)
	if err != nil {
		return err
	}
	cy, err = api.UpdateCycle(cy.ID, patch)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Updated cycle %s [%s] %s → %s\n", cy.Name, cy.Status, valueOrDash(cy.StartDate), valueOrDash(cy.EndDate))
	return nil
}

func runUsers(args []string) error {
	if len(args) > 0 && args[0] == "list" {
		args = args[1:]
	}
	fs := flag.NewFlagSet("user list", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "Output raw JSON")
	u := fs.String("url", "", "Velo server URL")
	tok := fs.String("token", "", "API token")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	users, err := newAPIClient(*u, *tok).ListUsers()
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(users)
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "EMAIL\tNAME\tROLE\tSTATUS")
	for _, usr := range users {
		status := "active"
		if usr.DisabledAt != nil {
			status = "disabled"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", cell(usr.Email), cell(usr.Name), usr.Role, status)
	}
	return tw.Flush()
}

func runBackup(args []string) error {
	fs := flag.NewFlagSet("backup", flag.ContinueOnError)
	dataDir := fs.String("data", "./data", "Data directory of the Velo server")
	out, err := parseWithName(fs, args)
	if err != nil {
		return err
	}
	if out == "" {
		return fmt.Errorf("usage: velo backup [--data ./data] <FILE.db>")
	}
	dbPath := filepath.Join(*dataDir, "velo.db")
	if _, err := os.Stat(dbPath); err != nil {
		return fmt.Errorf("no database at %s: %w", dbPath, err)
	}
	if err := db.Backup(dbPath, out); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Backed up %s to %s (uploads are files in %s; copy that folder too)\n",
		dbPath, out, filepath.Join(*dataDir, "uploads"))
	return nil
}

// runUploads works on the data directory directly, like backup: it is
// server-side maintenance, so it needs no login (SPEC.md, Invariant 3).
func runUploads(args []string) error {
	if len(args) == 0 || args[0] != "prune" {
		return fmt.Errorf("usage: velo uploads prune [--data ./data] [--apply]")
	}
	fs := flag.NewFlagSet("uploads prune", flag.ContinueOnError)
	dataDir := fs.String("data", "./data", "Data directory of the Velo server")
	apply := fs.Bool("apply", false, "Delete what is listed (default: only list it)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q; usage: velo uploads prune [--data ./data] [--apply]", fs.Arg(0))
	}
	dbPath := filepath.Join(*dataDir, "velo.db")
	if _, err := os.Stat(dbPath); err != nil {
		return fmt.Errorf("no database at %s: %w", dbPath, err)
	}
	st, err := db.Open(dbPath)
	if err != nil {
		return err
	}
	defer st.Close()
	rep, err := st.PruneUploads(filepath.Join(*dataDir, "uploads"), *apply)
	if rep != nil {
		for _, f := range rep.Files {
			fmt.Fprintf(stdout, "%-8s %10d  %s\n", f.Reason, f.Bytes, f.Name)
		}
	}
	if err != nil {
		if *apply && rep != nil {
			fmt.Fprintf(stdout, "Deleted %d files (%d bytes) before the error.\n", len(rep.Files), rep.Bytes)
		}
		return err
	}
	switch {
	case len(rep.Files) == 0:
		fmt.Fprintln(stdout, "Nothing to prune.")
	case *apply:
		fmt.Fprintf(stdout, "Deleted %d files (%d bytes).\n", len(rep.Files), rep.Bytes)
	default:
		fmt.Fprintf(stdout, "%d files (%d bytes) would be deleted. Run again with --apply to delete them.\n", len(rep.Files), rep.Bytes)
	}
	return nil
}

// viaSuffix marks changes made through an API token, e.g. " (via Claude Code)".
func viaSuffix(via string) string {
	if via == "" {
		return ""
	}
	return " (via " + via + ")"
}

func runAgent(args []string) error {
	fs := flag.NewFlagSet("agent", flag.ContinueOnError)
	cmdLine := fs.String("cmd", "", `Command to run per issue, e.g. 'claude -p {prompt}'. {prompt} and {issue} are replaced; without {prompt} the prompt goes to stdin. Runs without a shell.`)
	label := fs.String("label", "agent", `Only issues with this label ("" for any)`)
	project := fs.String("project", "", "Only this project")
	dir := fs.String("dir", ".", "Working directory for the command")
	timeout := fs.Duration("timeout", time.Hour, "Stop a run after this long")
	poll := fs.Duration("poll", time.Minute, "Also check for work this often")
	once := fs.Bool("once", false, "Handle at most one issue, then exit")
	dryRun := fs.Bool("dry-run", false, "Show the issue and command that would run; change nothing")
	u := fs.String("url", "", "Velo server URL")
	tok := fs.String("token", "", "API token (give the agent its own, limited to its projects)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	argv, err := agent.SplitCommand(*cmdLine)
	if err != nil {
		return err
	}
	if len(argv) == 0 {
		return fmt.Errorf("usage: velo agent --cmd '<command>' [--label agent] [--project KEY] [--once] [--dry-run]")
	}
	cfg := client.LoadConfig(*u, *tok)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP) // HUP: a closed terminal must stop the command's process group too
	defer stop()
	who := "any label"
	if *label != "" {
		who = "label " + *label
	}
	fmt.Fprintf(Stderr, "velo agent: watching %s for issues with %s (Ctrl+C to stop)\n", cfg.URL, who)
	return agent.Run(ctx, client.New(cfg.URL, cfg.Token), agent.Config{
		Project: *project, Label: *label, Cmd: argv, Dir: *dir,
		Timeout: *timeout, Poll: *poll, Once: *once, DryRun: *dryRun,
		URL: cfg.URL, Token: cfg.Token,
		Output: os.Stderr, // the operator's own command: its colors stay
	}, Stderr)
}
