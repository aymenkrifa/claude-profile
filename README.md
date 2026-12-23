# claude-profile

One command for the Claude Code accounts on this machine.

Each account lives in its own config directory, `~/.claude-<name>`, holding its
own credentials, settings, history and projects. `claude-profile` creates,
renames and removes those accounts along with everything that hangs off them —
the shell commands, the Claude Desktop instance, the VS Code window, the MCP
server paths and the Desktop session records.

Linux and macOS. Unofficial, and not affiliated with Anthropic.

```
$ claude-profile ls
PROFILE   CLASS     ACCOUNT               BROWSER        NOTES
acme      work      (not signed in)       (default)      desktop, work account (Acme)
personal  personal  you@example.com       open-chromium  active here, desktop, personal account
work      work      dev@acme.com  [Acme]  (default)      desktop, work account (Acme)
```

BROWSER is the `env.BROWSER` of that account's `settings.json`, the command
Claude Code spawns to open a URL; `(default)` means the account names none and
URLs follow the system opener. Not every link obeys it: the Claude in Chrome
flow resolves a browser from its own list (Chrome, Brave, Arc, Edge, Chromium,
Vivaldi, Opera, in that order), so an account can name one browser here and
still hand that flow another.

## Install

```sh
curl -fsSL https://claudeprofile.aymenkrifa.com/install.sh | sh
```

Then reload your shell (`exec zsh`, or open a new terminal), and that's it.

That URL serves this repository's `install.sh` from `main`, unchanged (see
`web/`); the same script is at
`https://raw.githubusercontent.com/aymenkrifa/claude-profile/main/install.sh`.

Installs the binary and the shell integrations under `~/.local`, never with
`sudo`, after verifying the archive against the release's `checksums.txt`. It
then hooks the integration into the startup file of the shell `$SHELL` names —
`~/.zshrc`, `~/.bashrc` (`~/.bash_profile` on macOS) or fish's `config.fish` —
as one marked block that puts `~/.local/bin` on PATH and sources the
integration. That block is the only thing written outside `~/.local`; rerunning
the installer replaces it, deleting it undoes it, and a startup file that
already sources the integration by hand is left alone. `--prefix DIR`,
`--version vX.Y.Z`, `--no-shell` and `--no-modify-rc` all work: pass them after
`sh -s --`.

To update later, `claude-profile update` (or `--check` to only look). It reruns
the installer against the prefix the binary lives in, refreshes the
startup-file block if the installer wrote one, and never adds one that isn't
there. A build from source says so and points at `git pull && make install`
instead.

From a clone instead:

```sh
make install          # ~/.local/bin/claude-profile + the shell integrations
```

Go 1.26+ to build, no third-party dependencies. `claude-profile desktop`
additionally needs Claude Desktop installed — a `claude-desktop` command on
PATH on Linux, `Claude.app` in `/Applications` or `~/Applications` on macOS.

## Shell integration

The integration is what gives each account its own commands. The install
script wires it up; after `make install`, or with `--no-modify-rc`, print the
line to add yourself:

```sh
claude-profile shell-init             # for whichever shell $SHELL names
claude-profile shell-init bash        # or name one: zsh, bash, fish
```

```
claude-<name>   the CLI bound to that account's CLAUDE_CONFIG_DIR
vs<name>        a VS Code window bound to the same account
```

Accounts are discovered from `~/.claude-*/profile.env` on every shell start,
with shell builtins only, so adding one never means editing the file and
nothing on that path spawns a process. That is also why `shell-init` prints a
`source` line rather than something to `eval`.

zsh, bash and fish, one file each, installed together whatever shell you use.
The bash one is written for bash 3.2 — the version macOS still ships — so it
keeps the accounts in parallel indexed arrays rather than using associative
arrays. All three read the same configuration and behave the same way; a test
compares them case by case.

By default every account is available in every terminal. Set a terminal map
and the `class` guard rail below turns on.

### class, and why it exists

`class` decides which terminals may reach an account. Map a terminal to a class
and the shell defines `claude-<name>` and `vs<name>` only for accounts of that
class, so a personal terminal cannot reach a work account by accident.
`claude-profile run <name>` is the deliberate escape hatch.

Set these **before** the `source` line. The maps are `name:value` pairs:

```zsh
# zsh, bash
CLAUDE_PROFILE_TERM_CLASS="ghostty:personal WezTerm:personal"
CLAUDE_PROFILE_CLASS_DEFAULT="work:acme personal:personal"
CLAUDE_PROFILE_FALLBACK_CLASS=work
```

```fish
# fish
set -g CLAUDE_PROFILE_TERM_CLASS ghostty:personal WezTerm:personal
set -g CLAUDE_PROFILE_CLASS_DEFAULT work:acme personal:personal
set -g CLAUDE_PROFILE_FALLBACK_CLASS work
```

zsh also accepts the associative-array spelling
(`typeset -gA CLAUDE_PROFILE_TERM_CLASS=( ghostty personal )`), and fish
accepts either a list or one space-separated string.

| | |
|---|---|
| `CLAUDE_PROFILE_TERM_CLASS` | terminal → class. Setting it is what turns filtering on |
| `CLAUDE_PROFILE_CLASS_DEFAULT` | class → the account a shell of that class starts in |
| `CLAUDE_PROFILE_FALLBACK_CLASS` | the class for a terminal the map does not name |
| `CLAUDE_PROFILE_DEFAULT` | with no terminal map, the account a shell starts in |
| `CLAUDE_PROFILE_STUB_CLAUDE` | `auto` (default), `always` or `never` — whether bare `claude` refuses and makes you name an account. `auto` does so only when more than one is in view |

Filtering is opt-in because the alternative fails quietly: `add` defaults an
account's class to its own name, and an account whose class nobody has mapped
would get no commands at all — indistinguishable from the tool not working.
With no map, `CLAUDE_CONFIG_DIR` is set only when the choice is unambiguous (a
single account, or `CLAUDE_PROFILE_DEFAULT`); otherwise bare `claude` lists the
accounts and asks.

## Commands

| | |
|---|---|
| `ls [-q]` | accounts, their class, who each is signed in as, and which browser each opens URLs with |
| `usage [name...] [--refresh] [--json]` | how much of each account's session and weekly limits is used — see [usage](#usage) |
| `ui [--monitor] [--browser CMD] [--no-open] [--foreground] [--port N]` | open the dashboard in your browser, or a full-screen monitor — see [ui](#ui) |
| `ui stop` | stop the dashboard early |
| `add <name> [--class work\|personal] [--label ...] [--from <profile>] [--no-desktop] [--login]` | create, or adopt an existing directory |
| `set <name> [--class ...] [--label ...] [--desktop=false]` | change metadata; regenerates the Desktop entry |
| `rename <old> <new> [--dry-run] [--rewrite-history] [--force]` | rename everywhere |
| `repath <name> --from <old> [--dry-run] [--force]` | finish a rename: rewrite an old name still written inside history |
| `rm <name> [--purge] [-y]` | unregister; `--purge` deletes the data |
| `run <name> [-- args...]` | run the CLI against one account |
| `login <name> [--email <e>] [--console] [--sso]` | sign in without opening a session, in a throwaway Chrome — see [login](#login) |
| `desktop <name> [args...]` | launch that account's Claude Desktop instance |
| `path <name>` | print its config directory |
| `doctor [name] [--deep]` | report path references that point at nothing |
| `peers [ls\|join\|leave\|sync\|clean\|service]` | peer groups: let sessions in different profiles find and message each other |
| `shell-init [zsh\|bash\|fish]` | print the line to add to that shell's startup file |
| `update [--check] [--version vX.Y.Z] [--force]` | install the latest release over this one, through the same installer |

Flags may be typed before or after the positional arguments.

## usage

```
$ claude-profile usage
PROFILE   SESSION (5H)            WEEK                    AS OF
personal  86% (resets Wed 16:40)  16% (resets Tue 21:00)  3m ago
work      ? (reset Wed 11:00)     28% (resets Tue 19:00)  7h ago
```

Reads the numbers Claude Code last cached in each account's `.claude.json`, so
it is instant and starts nothing. AS OF is when Claude Code fetched them; an
account you have not used for a while can be out of date, and `?` marks a
window that has started over since.

`--refresh` fetches current numbers first, by running `claude -p /usage` for
every account at once. That takes a few seconds and makes no model call. Claude
Code keeps numbers less than about a minute old, so AS OF can still say `1m ago`
right after. It exits non-zero if any account could not be refreshed, usually
because it is signed out.

`--json` prints the same as an array, one object per account, for scripts and
agents:

```json
{
  "profile": "work",
  "class": "work",
  "status": "ok",
  "fetched_at": "2026-12-23T15:12:04Z",
  "age_seconds": 12,
  "session": { "used_percent": 6, "resets_at": "2026-12-23T19:00:00Z", "resets_in_seconds": 13676 },
  "week": { "used_percent": 1, "resets_at": "2026-12-25T05:00:00Z", "resets_in_seconds": 136076 }
}
```

`status` is `ok`, `no_data` (nothing cached) or `refresh_failed`, which adds an
`error` and keeps any older numbers. Anything unknown is `null`, never `0`,
including `used_percent` once a window has reset. `ok` does not mean recent:
without `--refresh`, check `age_seconds`.

These are added when Claude Code recorded them: `used_percent_precise`,
`severity` and `started_at` in a window; `other_limits`, such as a weekly one for
a single model (`scoped`: the other models still work when it runs out);
`extra_usage`, while paid usage is turned on; and `week_by_product`.

An account that fails to refresh makes the command exit non-zero, but the array
is still printed in full, so go by each `status`. Messages go to stderr; parse
stdout alone. The work account with the most session room left:

```sh
claude-profile usage --refresh --json |
  jq -r '[.[] | select(.class == "work" and .session.used_percent != null)]
         | min_by(.session.used_percent).profile'
```

The cache is internal to Claude Code: if an update changes its format, accounts
show `never` until this is adapted.

## ui

```sh
claude-profile ui                      # http://127.0.0.1:4747, in your default browser
claude-profile ui --browser chromium   # or in this one
claude-profile ui --monitor            # full screen, for a spare display
claude-profile ui stop
```

A dashboard for these accounts. The Usage page is the one built so far;
Accounts, Peers and Health are listed as coming.

It runs in the background, gives the prompt back and stops a minute after its
last page closes; running `ui` again reopens it. `--foreground` keeps it in the
terminal until Ctrl-C.

The monitor shows the accounts and nothing else, sized for the screen, and keeps
the display awake. `--monitor` opens it as a bare Chromium or Chrome window with
a browser profile of its own; without one of those it opens in the default
browser, where F fills the screen. The button beside *Refresh* does the same
from the page, and Esc leaves it.

Usage marks the account with the most room left, in one class or in all of them.
Each limit is a block that fills up; the tick on its lower edge marks how much
of the window has passed. A used-up limit shows when it resets. One about to run
out says when, going by the last hour for the session and the last day for the
week, or by the window's average until History reaches back that far; hover over
any limit for details, including which products used the week.

Limits beyond those two, such as a weekly one for a single model, and paid extra
usage get a line under the blocks of the accounts that have them. Colors follow
Claude's own reading of each limit.

History charts past readings over 24 hours, 7 or 30 days. Claude Code keeps
none, so it holds only what was seen while the dashboard was open or `usage`
was run. Readings are kept for 90 days in `usage-history.jsonl` in the
account's own directory, so a rename or a purge includes them.

The page rereads Claude Code's cache every few seconds, which starts nothing.
*Refresh* does what `usage --refresh` does. Auto-refresh does it for the accounts
whose numbers are older than 1, 5 (the default) or 15 minutes, or a limit has reset;
it waits while the tab is in the background, unless notifications are on. An
account with a limit used up is left alone until one of its limits resets, unless
extra usage is paying for more; *Refresh* still includes it.

Settings has the theme, the style of the blocks, the auto-refresh interval, the
sort order, which accounts to show (hidden ones are not refreshed), whether to show those without data, such as
signed-out ones (off by default), and a notification when a limit passes 75, 80
or 90%. They are kept in
`~/.local/state/claude-profile/ui.json`, so every browser has the same ones.

To add a style of block, add a file to `cmd/claude-profile/ui/blocks` and
rebuild; Settings lists every file there. The first line is its name:

```css
/* Outline */
.limit {
  --track: 0%;  /* strength of the color behind the whole block */
  --level: 25%; /* and of the part that is used */
  --edge: 3px;  /* a bright line along the bottom, 0px for none */
}
.limit .meter { border: 1px solid var(--fill); }
```

Anything else in the block can be restyled the same way. `var(--fill)` is the
limit's color, and `&.monitor .limit` is a block in the full-screen monitor.

It listens on loopback only, refuses requests that arrive under any other host
name, and will not start a refresh for another website. Any user logged in to
this machine can open it while it runs; it shows account names and usage,
never emails or credentials.

## login

```sh
claude-profile login work                       # the saved email, pre-filled
claude-profile login work --email me@other.com  # sign it in as another account
claude-profile login work --sso                 # or --console for API billing
```

Signs a profile in without starting a session: it runs `claude auth login`
for that profile, so there is no `/login` to type. The account email the
profile was last signed in with is pre-filled on the sign-in page unless
`--email` names another; the other flags go to `auth login` as they are.

The sign-in page opens in a throwaway Chrome: an empty profile folder,
deleted when the window closes. Your everyday Chrome stays signed in to its
own account, so signing a work profile in never logs your personal browser
out (or the other way round). `add <name> --login` does the same right after
creating a profile.

## What a profile owns

| path | what |
|---|---|
| `~/.claude-<name>` | `CLAUDE_CONFIG_DIR` — credentials, settings, history, projects |
| `~/.config/Claude-<name>` (Linux)<br>`~/Library/Application Support/Claude-<name>` (macOS) | Claude Desktop's Electron user-data-dir |
| `~/.vscode-<name>` | VS Code user-data-dir, opened by the `vs<name>` function |
| `~/.local/bin/claude-desktop-<name>` | launcher shim |
| `~/.local/share/applications/claude-desktop-<name>.desktop` (Linux)<br>`~/Applications/Claude (<name>).app` (macOS) | application-menu entry |

The two that differ are the two the platforms disagree about: Electron puts an
app's data where the platform says it goes, and an application-menu entry is a
`.desktop` file on one and an `.app` bundle on the other. The macOS bundle is a
wrapper whose executable re-enters `claude-profile desktop <name>`, so the
launch flags live in one place, the same as the Linux shim.

A directory counts as a profile only if it contains a `profile.env` marker:

```
class=work
label=work account (Acme)
```

The marker is what stops unrelated dotfile directories from being listed as
accounts, and it is cheap enough for the shell integration to read with
builtins on every shell start.

## rename

Renaming is the reason this is a program rather than a shell script. The old
name is not only a directory: it is baked into files inside three different
directory trees. `rename` sorts every reference it finds and only rewrites what
has to change:

- **config** — the live settings the CLI reads: MCP server commands
  (`.claude.json`), the `statusLine` hook (`settings.json`), plugin install
  locations (`plugins/*.json`). Rewritten.
- **session** — Claude Desktop's Code-tab records, whose `cwd` / `claudeDir`
  point into the Electron user-data-dir. Rewritten, or the app lists sessions it
  can no longer open.
- **history** — transcripts, `history.jsonl`, `file-history`, debug logs. These
  are a record of what happened; rewriting them would falsify it, and nothing
  reads a path out of them. Left alone unless you pass `--rewrite-history`.
- **volatile** — shell snapshots, daemon locks, temp files. Regenerated on the
  next run.

Anything else near the top of the profile that still names the old path is
reported rather than silently missed.

```sh
claude-profile rename work g4 --dry-run   # every move and edit, changes nothing
claude-profile rename work g4
```

A path is only replaced where it appears as a whole path. Renaming `a` to `ab`
makes the old directory a prefix of every profile whose name starts with `a`, so
a blind substitution would turn a reference to `~/.claude-abc` — a profile that
is not being renamed — into `~/.claude-abbc`. A match counts only when the
characters on either side of it cannot be continuing a longer name.

Binary files are never rewritten, whatever the flags. The replacement path is
usually a different length, so substituting inside one shifts every following
byte and corrupts anything with an internal offset or length prefix — the `.pyc`
caches a job leaves behind, for instance. They are reported instead.

Only `claude-code-sessions/*/*/*.json` is touched inside the Electron
user-data-dir. The rest of it is LevelDB and IndexedDB, where the same
length-changing edit would break the store.

### repath

`rename` leaves history alone by default, so afterwards the transcripts still
name the old profile. `repath` is the second half, for when you decide you want
them changed after all:

```sh
claude-profile repath g4 --from work --dry-run
claude-profile repath g4 --from work
```

It refuses if `~/.claude-<old>` still exists — that situation is a rename, not a
repath. Only absolute paths are rewritten: a transcript quoting
`~/.claude-work` from an old shell config is describing a line that once
existed, and changing it would make the record wrong.

Safety: it refuses if the new name is taken anywhere, and refuses while any
process still has the profile open. The plan is computed before anything is
touched, moves happen before rewrites, and every file is written atomically
with its original mode — these sit next to credentials at `0600`.

That in-use check reads `/proc` on Linux and shells out to `lsof` on macOS, and
it fails closed: if it cannot look — no `/proc`, no `lsof`, an unsupported
platform — the command refuses rather than proceeding, because "nothing holds
this profile" and "I could not tell" must not reach the decision looking the
same. `--force` overrides either.

## peers

Claude Code sessions in one profile find each other with `ListAgents` and talk
with `SendMessage`. Sessions in different profiles cannot, though nothing
stops them underneath: every session listens on a socket in one shared
directory (`$XDG_RUNTIME_DIR/cc-socks`), and a session only *lists* the peers
it finds in its own `$CLAUDE_CONFIG_DIR/sessions/`.

Peer groups work like Docker networks. Profiles that share a group see each
other's sessions; a profile can be in several groups; and it is not transitive.

```sh
claude-profile peers join uni personal quinta      # creates the group
claude-profile peers join work g3 g4 quinta
claude-profile peers service install                # keep the links in step
claude-profile peers                                # groups, live sessions, who sees them
```

Here personal and quinta see each other, and quinta and g4 see each other, but
personal and g4 do not. Membership is a `groups=` line in each `profile.env`.
Nothing is linked until a group exists: class plays no part.

`peers sync` hardlinks each live session's `<pid>.json` and `<pid>.<hash>.key`
into the `sessions/` of every profile it shares a group with.

- **Why hardlinks:** Claude skips symlinks there, and a copy goes stale. A
  hardlink follows Claude's in-place rewrites, so busy/idle stays live.
- **Removing links:** a link is removed as soon as its session ends or the
  profiles stop sharing a group.
- **Telling a session's own file from a link:** the process's
  `CLAUDE_CONFIG_DIR` (read from `/proc` on Linux) decides, plus a manifest at
  `~/.local/state/claude-profile/peers.json`. The manifest lists every link
  this tool made, and is the only thing `peers clean` ever deletes.
- **The service:** `peers sync --watch` (the systemd user service) syncs every
  second and removes all its links when stopped. On macOS there is no service
  yet: run `peers sync --watch` yourself.

Caveats:
- **Groups are not a security boundary.** They decide who is listed where, not
  who can connect: any process of this user can already reach any session's
  socket.
- **Linked sessions can hand each other work.** A session linked into another
  profile can be asked to do work by that profile's sessions. Think twice
  before putting a work and a personal profile in one group.
- **It relies on Claude Code internals.** These are the file names, the lstat
  check and the in-place rewrite. If an update changes them, sessions stop
  seeing each other; nothing is corrupted. A file Claude starts replacing
  atomically is re-linked on the next tick.

## doctor

Reports absolute references to a profile directory that no longer exists —
usually the residue of a rename done by hand. Only live config counts as a
fault; `--deep` also searches history and caches, and reports what it finds
there separately, because a transcript naming a path that used to exist is a
record rather than a fault.

## Layout

```
cmd/claude-profile/     CLI: one file per command
cmd/claude-profile/ui/  the dashboard's page, embedded in the binary
internal/profile/       discovery, the profile.env marker, cached usage
internal/paths/         where every artefact of a profile lives, per platform
internal/rewrite/       the rename engine: classify, plan, apply
internal/desktop/       launcher shim, .desktop entry and .app bundle
internal/inuse/         which processes hold a profile open (/proc, lsof)
internal/fsx/           atomic writes, moves
shell/                  the zsh, bash and fish integrations
install.sh              downloads a release, verifies it, installs it
test/e2e.sh             install, then add / rename / rm a profile in real shells (make e2e)
```

```sh
make        # fmt, vet, test, build
make test
make dist   # the release archives for all four platforms
```

`paths.Layout` carries the platform as a field rather than reading
`runtime.GOOS` at each use, so the macOS layout — and the `.app` bundle
generated from it — is exercised by tests running on Linux, and the other way
round. What that cannot cover is the code that actually calls `lsof` and
launches `Claude.app`; CI runs the suite on macOS for those.

`rm --purge` asks for confirmation before it removes anything at all, including
the `profile.env` marker: an aborted purge has to leave the account exactly as
it was, not unregistered.

## License

MIT.
