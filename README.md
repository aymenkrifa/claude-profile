# claude-profile

One command for the Claude Code accounts on this machine.

Each account has its own config directory, `~/.claude-<name>`. `claude-profile`
creates, renames and removes accounts along with everything tied to them: shell
commands, Claude Desktop, VS Code, MCP server paths and session records.

Linux and macOS. Unofficial, and not affiliated with Anthropic.

```
$ claude-profile ls
PROFILE   CLASS     ACCOUNT               BROWSER        NOTES
acme      work      (not signed in)       (default)      desktop, work account (Acme)
personal  personal  you@example.com       open-chromium  active here, desktop, personal account
work      work      dev@acme.com  [Acme]  (default)      desktop, work account (Acme)
```

BROWSER is `env.BROWSER` from the account's `settings.json`. Claude in Chrome
ignores it and picks a browser from its own list.

## Install

```sh
curl -fsSL https://claudeprofile.aymenkrifa.com/install.sh | sh
```

Then open a new terminal.

The script verifies the release's checksum and installs under `~/.local`, without
`sudo`. It also adds one marked block to your shell's startup file; delete the
block to undo that. Options go after `sh -s --`: `--prefix DIR`,
`--version vX.Y.Z`, `--no-shell`, `--no-modify-rc`.

Update with `claude-profile update`.

From a clone, with Go 1.26+:

```sh
make install
claude-profile shell-init   # prints the line to add to your startup file
```

`claude-profile desktop` also needs Claude Desktop: `claude-desktop` on PATH
on Linux, `Claude.app` on macOS.

## Shell integration

In zsh, bash and fish, every account gets two commands:

```
claude-<name>   the CLI, using that account
vs<name>        a VS Code window using that account
```

New accounts are picked up when a shell starts.

### Limit accounts by terminal

By default every terminal can use every account. To keep, say, work accounts out
of your personal terminal, map terminals to classes **before** the `source` line:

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

| | |
|---|---|
| `CLAUDE_PROFILE_TERM_CLASS` | terminal → class; setting it turns filtering on |
| `CLAUDE_PROFILE_CLASS_DEFAULT` | class → the account its shells start in |
| `CLAUDE_PROFILE_FALLBACK_CLASS` | class for terminals not in the map |
| `CLAUDE_PROFILE_DEFAULT` | without a map, the account shells start in |
| `CLAUDE_PROFILE_STUB_CLAUDE` | whether bare `claude` makes you name an account: `auto` (default; only when several are available), `always` or `never` |

An account's class defaults to its own name, so once a map is set, give each
account a class the map uses. `claude-profile run <name>` works from any terminal.

## Commands

| | |
|---|---|
| `ls [-q]` | list accounts |
| `usage [name...] [--refresh] [--json]` | session and weekly limits used; see [usage](#usage) |
| `ui [--monitor] [--browser CMD] [--no-open] [--foreground] [--port N]` | open the dashboard; see [ui](#ui) |
| `ui stop` | stop the dashboard |
| `add <name> [--class work\|personal] [--label ...] [--from <profile>] [--no-desktop] [--login]` | create an account, or adopt an existing directory |
| `set <name> [--class ...] [--label ...] [--desktop=false]` | change its metadata |
| `rename <old> <new> [--dry-run] [--rewrite-history] [--force]` | rename it everywhere; see [rename](#rename) |
| `repath <name> --from <old> [--dry-run] [--force]` | replace an old name left in history |
| `rm <name> [--purge] [-y]` | unregister; `--purge` deletes the data, after asking |
| `run <name> [-- args...]` | run the CLI with one account |
| `login <name> [--email <e>] [--console] [--sso]` | sign in; see [login](#login) |
| `desktop <name> [args...]` | launch its Claude Desktop |
| `path <name>` | print its config directory |
| `doctor [name] [--deep]` | find references to profile directories that no longer exist; `--deep` includes history and caches |
| `peers [ls\|join\|leave\|sync\|clean\|service]` | let sessions in different profiles message each other; see [peers](#peers) |
| `shell-init [zsh\|bash\|fish]` | print the line for your startup file |
| `update [--check] [--version vX.Y.Z] [--force]` | install the latest release |

## usage

```
$ claude-profile usage
PROFILE   SESSION (5H)            WEEK                    AS OF
personal  86% (resets Wed 16:40)  16% (resets Tue 21:00)  3m ago
work      ? (reset Wed 11:00)     28% (resets Tue 19:00)  7h ago
```

Shows the numbers Claude Code last cached, so they can be old. `?` means the
window has reset since. `--refresh` fetches current numbers first, which takes a
few seconds and makes no model call.

`--json` prints an array with one object per account:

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

- `status` is `ok`, `no_data` or `refresh_failed` (adds `error`, keeps older
  numbers). `ok` can still be old: check `age_seconds`.
- Unknown values are `null`, never `0`.
- Present when known: `used_percent_precise`, `severity` and `started_at` in a
  window; `other_limits`, `extra_usage` and `week_by_product` on the account.
- If any refresh fails, the exit code is non-zero but the array is still complete.

The work account with the most session room left:

```sh
claude-profile usage --refresh --json |
  jq -r '[.[] | select(.class == "work" and .session.used_percent != null)]
         | min_by(.session.used_percent).profile'
```

## ui

```sh
claude-profile ui                      # http://127.0.0.1:4747, in your default browser
claude-profile ui --browser chromium   # or in this one
claude-profile ui --monitor            # full screen, for a spare display
claude-profile ui stop
```

A dashboard of every account's usage. It runs in the background and stops a
minute after its last page closes.

- **Now** shows each limit as a block that fills up. The tick on its lower edge
  is how much of the window has passed. Hover for details.
- **History** charts the last 24 hours, 7 or 30 days, from readings taken while
  the dashboard was open or `usage` was run. They are kept for 90 days.
- **Auto-refresh** runs every 5 minutes by default. It skips hidden accounts and
  used-up ones, and pauses in a background tab unless notifications are on.
- **Settings** are shared by all browsers, in `~/.local/state/claude-profile/ui.json`.

It listens on loopback only. Any user logged in to this machine can open it, and
sees account names and usage but never emails or credentials.

To add a block style, put a file like this in `cmd/claude-profile/ui/blocks` and
rebuild:

```css
/* Outline */
.limit {
  --track: 0%;  /* strength of the color behind the whole block */
  --level: 25%; /* and of the part that is used */
  --edge: 3px;  /* a bright line along the bottom, 0px for none */
}
.limit .meter { border: 1px solid var(--fill); }
```

The first line is its name in Settings, and `var(--fill)` is the limit's color.

## login

```sh
claude-profile login work                       # the saved email, pre-filled
claude-profile login work --email me@other.com  # another account
claude-profile login work --sso                 # or --console for API billing
```

Signs in through a throwaway Chrome window, so your everyday browser stays signed
in to its own account. `add <name> --login` does the same for a new profile.

## What a profile owns

| path | what |
|---|---|
| `~/.claude-<name>` | credentials, settings, history, projects |
| `~/.config/Claude-<name>` (Linux)<br>`~/Library/Application Support/Claude-<name>` (macOS) | Claude Desktop data |
| `~/.vscode-<name>` | VS Code data |
| `~/.local/bin/claude-desktop-<name>` | Desktop launcher |
| `~/.local/share/applications/claude-desktop-<name>.desktop` (Linux)<br>`~/Applications/Claude (<name>).app` (macOS) | application-menu entry |

A directory counts as a profile only if it contains a `profile.env`:

```
class=work
label=work account (Acme)
```

## rename

```sh
claude-profile rename work g4 --dry-run   # show every move and edit
claude-profile rename work g4
```

Moves the directories and updates the paths in live config and Claude Desktop's
session records. Transcripts and other history keep the old name unless you pass
`--rewrite-history`, or change them later:

```sh
claude-profile repath g4 --from work
```

Binary files are never edited, only reported. Both commands refuse to run while
the profile is in use, or if that can't be checked (macOS needs `lsof`);
`--force` overrides this.

## peers

Claude Code sessions can only find and message sessions in their own profile.
Profiles that share a peer group can reach each other's:

```sh
claude-profile peers join uni personal quinta      # creates the group
claude-profile peers join work g3 g4 quinta
claude-profile peers service install                # keep sessions linked
claude-profile peers                                # groups, live sessions, who sees them
```

Here quinta sees both personal and g4, but those two don't see each other. The
service is Linux only; on macOS, run `claude-profile peers sync --watch` yourself.

- **Groups are not a security boundary.** Any process of your user can already
  reach any session.
- **Linked sessions can give each other work.** Think twice before grouping a
  work and a personal profile.

Both `usage` and `peers` rely on Claude Code internals, so an update to it can
break them until this tool is adapted.

## Development

```sh
make        # fmt, vet, test, build
make e2e    # install, then add, rename and rm a profile in real shells
make dist   # release archives
```

Commands are in `cmd/claude-profile/`, the dashboard page in its `ui/`, the rest
in `internal/`, and the shell integrations in `shell/`.

## License

MIT.
