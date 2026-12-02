# memcp

A stdio MCP server exposing a single `memory` tool with `view`, `create`, `str_replace`, `insert`, `delete`, and `rename` commands over `/memories/global` and `/memories/project`, modeled on Anthropic's memory tool. Memory is stored as plain markdown files and shared by Claude Code and pi. The name is mem + MCP.

## Build

```sh
./build.sh
```

This produces a static `./memcp` binary (`CGO_ENABLED=0`) with the version taken from `git describe`.

Link it into your path so a rebuild updates the installed binary:

```sh
ln -s "$PWD/memcp" ~/.local/bin/memcp
```

Restart agent sessions after rebuilding.

## Configuration

Store root, first match:

1. `MEMCP_DIR`
2. `$XDG_DATA_HOME/memcp` (only if `XDG_DATA_HOME` is absolute)
3. `~/.local/share/memcp`

The root is created lazily on first write. The server refuses to start if the path is relative or exists as a non-directory.

The project is the git root (first ancestor containing `.git`, file or directory) of the server's working directory, or of `MEMCP_PROJECT` if set (which must be absolute). Each git worktree gets its own project memory. The project key is its path with every non-alphanumeric character replaced by `-`, e.g. `/home/u/src/foo` becomes `projects/-home-u-src-foo/`. A hidden `.path` file in that directory guards against key collisions.

```text
<store>/
├── global/
│   └── *.md
└── projects/
    └── <key>/
        ├── .path
        └── *.md
```

Hidden files are never listed or addressable, so the store itself can be a git repository.

`memcp -version` prints the version and `memcp -help` shows usage. Logs go to stderr.

## Integration

### Claude Code

```sh
claude mcp add --scope user memcp -- memcp
```

Add `-e MEMCP_DIR=<dir>` only to override the store.

In `~/.claude/settings.json`, disable Claude Code's own memory and allow the tool:

```json
{
  "autoMemoryEnabled": false,
  "permissions": {"allow": ["mcp__memcp__memory"]}
}
```

Claude Code may defer MCP tools: only the name is visible until tool search loads it, which is why the global instruction line below names the tool.

### pi

```sh
pi mcp add memcp --exposure direct -- memcp
```

This writes the global `mcp.json` in pi's agent directory. `direct` declares the tool to the model. With direct exposure pi does not include the server instructions in the system prompt, so the instruction line below is what tells the model about memory.

### Global instructions

Put the same line in `~/.claude/CLAUDE.md` and pi's `AGENTS.md` (or in one file imported by both):

> You have persistent memory shared with other agents: the `mcp__memcp__memory` tool (`/memories/global` for cross-project knowledge, `/memories/project` for the current project; `view /memories` shows which project is active). Check it at the start of non-trivial work or when the user refers to earlier sessions, and save what a future session would otherwise rediscover. Do not use any other memory mechanism.

### Sandboxes

Both clients start the server in the session directory, so no per-project configuration is needed. Inside a sandbox, mount the store directory read-write; otherwise writes land in the sandbox's ephemeral filesystem and are lost. Mount each project at a stable path, since the project key is the path as seen inside the sandbox.
