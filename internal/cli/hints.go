package cli

import (
	"errors"
	"flag"
	"fmt"
	"net/http"
	"strings"

	"github.com/parabol123654/velo/internal/client"
)

// The helpers here turn an error into one that says what to do next.

// withHints adds the next step to errors any command can meet.
func withHints(err error) error {
	var ae *client.APIError
	if errors.As(err, &ae) && ae.Status == http.StatusUnauthorized {
		return fmt.Errorf("%w\nThe server did not accept the token. Log in with: velo login --url <URL> --token <velo_...> (make a token in the web UI under Settings → API & MCP) or --email <EMAIL> (password from VELO_PASSWORD), or set VELO_TOKEN", err)
	}
	return err
}

// positional refuses a flag among args[1..n], the words a command reads by
// position (its references). The flag parser stops at the first of them, so
// a flag there would be sent to the server as a reference, and the flags
// after it would be ignored.
func positional(args []string, n int, usage string) error {
	for i := 1; i <= n && i < len(args); i++ {
		if a := args[i]; len(a) > 1 && strings.HasPrefix(a, "-") {
			return fmt.Errorf("%q is a flag where a reference belongs: put the reference first, then the flags (%s)", a, usage)
		}
	}
	return nil
}

// notFound names what was not found and how to find it. Only the server's
// bare "not found" is replaced: a 404 that says more ("DEV-1 and DEV-2 are
// not linked") keeps its words.
func notFound(err error, what, find string) error {
	var ae *client.APIError
	if errors.As(err, &ae) && ae.Status == http.StatusNotFound && ae.Message == "not found" {
		return fmt.Errorf("%s not found (%s)", what, find)
	}
	return err
}

const findIssue = "velo issue list or velo search finds issues"

// issueNotFound is notFound for an issue reference.
func issueNotFound(err error, ref string) error {
	return notFound(err, "issue "+ref, findIssue)
}

// badState lists project's states when the server refused the state name.
func badState(c *client.Client, err error, project, state string) error {
	var ae *client.APIError
	if state == "" || project == "" || !errors.As(err, &ae) || ae.Status != http.StatusBadRequest || !strings.Contains(ae.Message, "state") {
		return err
	}
	b, perr := c.GetProject(project)
	if perr != nil || len(b.States) == 0 {
		return err
	}
	names := make([]string, len(b.States))
	for i, st := range b.States {
		names[i] = st.Name
	}
	return fmt.Errorf("state %q is not a state of %s; use one of: %s", state, b.Project.Key, strings.Join(names, ", "))
}

// parseFlags parses args as flags only. The flag parser stops at the first
// word that is not a flag, so a stray word would silently drop every flag
// after it, --json, --url and --token included: it is refused instead.
func parseFlags(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q (quote text that has spaces; flags go after the arguments)", fs.Arg(0))
	}
	return nil
}

// ownFlag reports whether word is one of fs's flags (-x, --x or --x=v).
func ownFlag(fs *flag.FlagSet, word string) bool {
	if !strings.HasPrefix(word, "-") {
		return false
	}
	name, _, _ := strings.Cut(strings.TrimLeft(word, "-"), "=")
	return name != "" && fs.Lookup(name) != nil
}
