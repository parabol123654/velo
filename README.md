# Velo

[![M8ven Score](https://m8ven.ai/badge/mcp/parabol123654/velo)](https://m8ven.ai/mcp/parabol123654/velo?s=readme)

A small, self-hosted issue tracker for individuals, small teams and their coding agents. One binary (~13 MB, web UI and font embedded), one SQLite file, no external services.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/board-dark.png">
  <img alt="The Velo board: columns Backlog, Todo, In Progress, In Review, Done and Canceled, each issue card with its state glyph, priority, labels and assignee" src="docs/screenshots/board-light.png">
</picture>

- Projects with `DEV-1` style keys, sub-issues, labels, priorities, start and due dates, cycles (sprints) and `blocks` links.
- Board with drag and drop, list, backlog and timeline (Gantt) views, live updates. On the timeline, drag a bar's ends or use ←/→ and Shift+←/→ to change its dates. Shortcuts: `Ctrl/Cmd+K` search, `C` new issue, `J`/`K` move, `Enter` or `Space` open, `Shift+←`/`Shift+→` move a card to the next column, `Esc` close the topmost dialog or panel. Theme: System, Light or Dark (sidebar footer), remembered per browser.
- One-line filters, saved per user: `assignee:me is:open label:bug priority:>=high login`, or `is:overdue` for issues past their due date. Full-text search ignores accents (`dang nhap` finds `đăng nhập`).
- Markdown with pasted screenshots and clickable `- [ ]` checklists.
- An Inbox: you watch issues you create, are assigned to or comment on (or press Watch), and hear live when someone else comments, changes the state or reassigns them. In-app only, no email.
- A CLI, an MCP server and an agent runner, so coding agents work on the same board as people.
- First visitor becomes admin, others join by invite link. API tokens can be read-only or limited to projects. No mail server.
- Import from GitHub Issues, Jira or Linear; export a project to Markdown or JSON.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/drawer-dark.png">
  <img alt="An issue open in the side panel: status, assignee, cycle, due date, labels, a Markdown checklist, activity and comments" src="docs/screenshots/drawer-light.png">
</picture>

[SPEC.md](./SPEC.md) describes every behavior in detail.

## Run

From a [release binary](https://github.com/parabol123654/velo/releases):

```bash
sha256sum -c --ignore-missing checksums.txt   # releases from v0.4.0 on; macOS: shasum -a 256 -c
./velo serve --addr :8080 --data ./data
```

From source (Go 1.26+, Node.js 20+, GNU Make):

```bash
git clone https://github.com/parabol123654/velo.git && cd velo
make build && ./velo serve --data ./data
```

To look around first, `make demo` builds Velo and runs it on http://127.0.0.1:8080 with a sample project ([demo/demo.json](./demo/demo.json)); sign in as `demo@velo.local` with `demo-velo`. Its data lives in a temporary directory that Ctrl-C deletes, and it leaves your own `velo login` config alone. Another address: `make demo VELO_DEMO_ADDR=127.0.0.1:9090`; keep it on localhost, since the password is the one printed here.

With Docker (`linux/amd64` and `linux/arm64` images from v0.4.0 on; `latest` is the newest full release):

```bash
docker run -d -p 8080:8080 -v velo-data:/data ghcr.io/parabol123654/velo:latest
# or build it: docker build --build-arg VERSION=$(git describe --tags --always) -t velo .
```

The image runs Velo as a user that is not root (`velo`, uid 10001), which owns the named volume `velo-data`. To keep the data in a directory instead, create it first and run as yourself: `mkdir -p data` and add `--user "$(id -u):$(id -g)" -v "$(pwd)/data:/data"` in place of `-v velo-data:/data`; in a root shell, run `chown 10001:10001 data` and leave out `--user`, or Velo runs as root again. A data directory Velo cannot write stops it with "this user cannot write the data directory". Docker made the directory as root because it did not exist: create it first, or chown it. Data made by an older image also belongs to root: give it to the new owner once, with `sudo chown -R "$(id -u):$(id -g)" data` for a directory, or `docker run --rm --user 0 -v velo-data:/data --entrypoint chown ghcr.io/parabol123654/velo:latest -R 10001:10001 /data` for a named volume. With `--user`, the container has no home directory for `velo login`: pass `-e HOME=/tmp` to `docker exec`, or give `--url` and `--token` to each command.

Open http://localhost:8080 and create the admin account, or, without a browser (a server, CI, a script):

```bash
VELO_PASSWORD='a long password' ./velo setup --url http://127.0.0.1:8080 --email you@example.com --name "Your Name"
```

It makes the first admin and an API token, and saves the token for the CLI and MCP as `velo login` does; `--password-stdin` reads the password from stdin instead. Data lives in `velo.db` and `uploads/` in the data directory (`/data` in the container); one server at a time can use a data directory. `/api/health` answers 200 only when the database can be read. Refused requests and failed logins are logged to stderr, without passwords or tokens. `--trust-proxy` and `--github-secret` can also be set with `VELO_TRUST_PROXY=1` and `VELO_GITHUB_WEBHOOK_SECRET`, which is handy in Docker.

**Behind a reverse proxy** that terminates HTTPS, add `--trust-proxy`: the session cookie becomes `Secure` and failed logins are counted per client. The proxy must set `X-Forwarded-Proto` and `X-Forwarded-For` (Caddy does; in nginx, `proxy_set_header X-Forwarded-Proto $scheme;` and `proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;`). Leave it off when clients reach Velo directly, since anyone can send these headers. nginx also refuses request bodies over 1 MB by default, which breaks uploads (up to 20 MB) and imports (up to 32 MB): add `client_max_body_size 32m;`. Details: [SPEC.md](./SPEC.md#accounts-and-access).

## CLI

Create an API token in Settings, or sign in with your password (from `VELO_PASSWORD` or `--password-stdin`), then:

```bash
./velo login --url http://127.0.0.1:8080 --token velo_xxx   # or: --email you@example.com
./velo project create DEV "Core Platform"
./velo issue create --project DEV --title "Fix login redirect" --priority 3 --label bug
./velo issue update DEV-1 --state "In Progress" --assignee me --start 2026-12-01 --due 2026-12-31
./velo issue comment DEV-1 "Reproduced locally."
./velo search 'assignee:me is:open priority:>=high login'
./velo inbox            # your unread notifications; --all for read ones too
./velo issue next --project DEV --json   # --json prints the API's answer, for scripts and agents
```

Run `./velo` with no arguments for every command. `VELO_URL` and `VELO_TOKEN` override the saved config.

## Import from GitHub, Jira or Linear

Create the project first, then:

```bash
./velo import github OWNER/REPO --project DEV --dry-run      # see what would happen
./velo import github OWNER/REPO --project DEV --map-user octocat=an@example.com
./velo import jira jira-export.csv --project DEV --state-map "QA=In Review"
./velo import linear linear-export.csv --project DEV
```

The import runs on your machine and goes through the API, so a GitHub token (`GITHUB_TOKEN` or `--github-token`) never reaches Velo. Issues get new `DEV-N` numbers and a line linking to the original; labels, cycles (milestones, sprints), parents, comments and links come along. Running it again skips what is already imported and adds only what is new. For Jira use "Export CSV (all fields)". What maps to what: [SPEC.md](./SPEC.md#integrations).

## Coding agents

Give each agent its own API token (Settings), limited to the projects it works on. Its changes show "via <token name>", and every change reaches open boards at once, because the CLI and MCP server go through the same HTTP API as the web UI.

**MCP.** `velo mcp` is an MCP server over stdio. For Claude Code, Cursor and similar:

```json
{
  "mcpServers": {
    "velo": {
      "command": "/path/to/velo",
      "args": ["mcp"],
      "env": { "VELO_URL": "http://127.0.0.1:8080", "VELO_TOKEN": "velo_xxx" }
    }
  }
}
```

From the release image instead of a binary (the server address as the container sees it):

```json
{
  "mcpServers": {
    "velo": {
      "command": "docker",
      "args": ["run", "-i", "--rm", "--entrypoint", "velo", "-e", "VELO_URL", "-e", "VELO_TOKEN", "ghcr.io/parabol123654/velo:v0.4.0", "mcp"],
      "env": { "VELO_URL": "http://host.docker.internal:8080", "VELO_TOKEN": "velo_xxx" }
    }
  }
}
```

[server.json](./server.json) describes the same in the [MCP Registry](https://github.com/modelcontextprotocol/registry) format, so registries and MCP clients can start the server without reading this page.

`delete_issue` is off by default, since deletion is permanent and an agent can be talked into it by text in an issue; add `"--allow-delete"` to `args` to turn it on.

A typical loop: `next_issue` → `claim_issue` → work → `check_item` per acceptance criterion → `add_comment` → `update_issue` to In Review. The `work_on_issue` prompt walks an agent through it. Tools, resources and prompts: [SPEC.md](./SPEC.md#integrations).

**Agent runner.** `velo agent` runs a coding agent on your machine for each issue labeled `agent`. New projects have no such label: create it first with `./velo label create --project DEV agent`, or pass `--label` with one you have (`--label ""` takes any issue).

```bash
VELO_URL=http://127.0.0.1:8080 VELO_TOKEN=velo_xxx ./velo agent --cmd 'claude -p {prompt}' --dir ~/code/myrepo
```

It claims the issue, runs the command (without a shell; `{prompt}` and `{issue}` are filled in, or the prompt goes to stdin) and comments the exit code and the end of the output. The command gets `VELO_URL`, `VELO_TOKEN` and `VELO_ISSUE`, so an agent with the MCP server can tick checklist items and move the issue itself. One issue at a time; a failed run stays assigned and is not retried. A command that cannot start, settings that cannot work, or a refused token stop the runner with an error, and an issue it had just claimed is given back. It wakes on live events and also checks every `--poll` (1m), in case it missed one. Flags: `--label`, `--project`, `--timeout` (1h), `--poll` (1m), `--once`, `--dry-run`.

## GitHub webhook

Start Velo with `--github-secret <secret>`. In the GitHub repo, add a webhook (Settings > Webhooks) with payload URL `https://<your-velo-host>/api/webhooks/github`, content type `application/json`, the same secret, and the events "Pushes" and "Pull requests". Velo must be reachable from GitHub.

Commits and pull requests that mention `DEV-42` get a comment on DEV-42. `Fixes`, `Closes` or `Resolves DEV-42` on the default branch, or in a pull request merged into it, moves the issue to Done. These comments are posted by a built-in "GitHub" user and name the commit author.

## Outgoing webhooks

To send issue and comment events to a chat tool or a script, an admin opens Settings > Webhooks, adds the URL (for every project or one), and copies the signing secret, which is shown only once. "Send test" posts a `webhook.test` event and shows the reply.

Each event is a `POST` with a JSON body `{"type": "issue.updated", "payload": {...}, "sent_at": "..."}` and the headers `X-Velo-Event` and `X-Velo-Signature: sha256=<hex>`. Check the signature by computing HMAC-SHA256 of the raw body with the secret, for example in Python:

```python
import hashlib, hmac
expected = "sha256=" + hmac.new(secret.encode(), body, hashlib.sha256).hexdigest()
ok = hmac.compare_digest(expected, request.headers["X-Velo-Signature"])
```

A delivery that fails (no 2xx reply within 10 seconds) is retried up to three times, after 1 second, 10 seconds and 1 minute (4 attempts in all, always to the webhook's current URL); Settings shows the latest result. Deliveries still waiting when Velo stops are not sent. A retry resends the same body, `sent_at` included, so it can be a couple of minutes old; to stop a captured request from being replayed later, also reject one whose `sent_at` is more than about 5 minutes old.

## Backup

```bash
./velo backup --data ./data backup-$(date +%F).db   # safe while the server runs
cp -r ./data/uploads backup-uploads/
```

Backup only reads the database and never upgrades its schema, so a newer `velo` binary can back up the data of an older running server. It also works for a user who can read the data directory but not write it, while the server is stopped; if the server is running, left a `velo.db-wal` holding changes, or starts during such a backup (the backup holds `velo.lock` so it cannot), the backup refuses and says to run it as the server's user. Don't copy `velo.db` alone while the server runs: recent writes may still be in `velo.db-wal`. To restore, stop Velo and put the backup in place as `data/velo.db`. In Docker: `docker exec <container> velo backup --data /data /data/backup.db`.

Older versions kept uploads after their issue was deleted. `./velo uploads prune --data ./data` lists unused uploads older than a day; add `--apply` to delete them.

## Development

```bash
make check                  # what CI runs: build, vet, gofmt, pinned actions and images, Go and web tests
make race                   # go test -race (needs a C compiler)
cd web && npm run dev       # UI on :5173, proxies /api to a running ./velo serve on :8080
```

Start with [CONTRIBUTING.md](./CONTRIBUTING.md) (setup, rules, pull requests). The code map is in [SPEC.md](./SPEC.md#code-map); coding agents also read [AGENTS.md](./AGENTS.md). Open work is in [GitHub Issues](https://github.com/parabol123654/velo/issues), security reports go through [SECURITY.md](./SECURITY.md).

## License

MIT. The embedded Be Vietnam Pro font is under the SIL Open Font License 1.1 ([web/public/fonts/OFL.txt](./web/public/fonts/OFL.txt)).
