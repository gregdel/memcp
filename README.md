# memcp

A stdio MCP server exposing a single `memory` tool with `view`, `create`, `str_replace`, `insert`, `delete`, and `rename` commands over `/memories/global` and `/memories/project`, modeled on Anthropic's memory tool. Memory is stored as plain markdown files and shared by Claude Code and pi. The name is mem + MCP.

## Install

[Releases](https://github.com/gregdel/memcp/releases) provide static binaries for Linux and macOS on amd64 and arm64, with a `SHA256SUMS` file:

```sh
tar -xzf memcp-<version>-linux-amd64.tar.gz
install -m755 memcp-<version>-linux-amd64/memcp ~/.local/bin/memcp
```

Pushing a `v*` tag runs the tests, builds the archives and publishes the release.

## Build

```sh
./build.sh
```

This produces a static `./memcp` binary (`CGO_ENABLED=0`) with the version taken from `git describe`. `./build.sh <output>` writes elsewhere, and `GOOS`/`GOARCH` select another target.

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

The root is created lazily on first write. The server refuses to start if the path is relative or exists as a non-directory. The store filesystem must support hard links for atomic file creation without overwrites.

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

## Network mode

One server can hold the store for every agent, on any machine. Agents keep a local stdio entry that forwards to it.

### Tokens

Clients authenticate with tokens from a static file, one `name token` line per client. They send the token as `Authorization: Bearer <token>` or, if they cannot set `Authorization`, as `X-API-Key: <token>`. Blank lines and lines starting with `#` are ignored. The name only appears in the server's logs. Every valid token grants full access to the shared store. Project selection and client permission prompts are not server-side access controls.

```sh
umask 077
memcp token laptop >> ~/.config/memcp/tokens
memcp token phone >> ~/.config/memcp/tokens
```

The server refuses a token file that group or others can access. It reads the file at startup, so restart it to add or revoke a token.

### Server

```sh
memcp serve -listen 0.0.0.0:8080 -tokens ~/.config/memcp/tokens
```

This serves stateless Streamable HTTP at `/mcp`, with the store chosen as in [Configuration](#configuration). The server speaks plain HTTP: run it on a trusted network, or put a TLS reverse proxy in front of it. A reverse proxy on the same host that forwards to `127.0.0.1` must set `Host` to the loopback address. Otherwise the SDK's DNS-rebinding protection answers 403. [`contrib/nginx.conf`](contrib/nginx.conf) is an nginx example that terminates TLS on port 443, keeps the upstream `Host`, and disables buffering for event streams. It is also included in release archives.

The project comes from the `X-Memcp-Project` header, a percent-encoded absolute path. The server only uses that path to name the project's memory directory and never looks at it on disk. A request without the header has no current project. `memory` and `todo` can only use the global scope, and `plan` defaults to global. `plan` and `other_project` can still discover and select an explicit project.

### systemd

[`contrib/memcp.service`](contrib/memcp.service) runs the server as a systemd user service. It is also included in release archives.

```sh
install -Dm644 contrib/memcp.service ~/.config/systemd/user/memcp.service
systemctl --user daemon-reload
systemctl --user enable --now memcp
loginctl enable-linger
```

The unit runs `~/.local/bin/memcp` and listens on `127.0.0.1:8080` with the tokens in `~/.config/memcp/tokens`. To change any of these, edit `ExecStart` with `systemctl --user edit --full memcp`. `enable-linger` keeps the server running while you are logged out.

To keep the store in another folder, the unit has commented lines that bind-mount it over `~/.local/share/memcp`, visible to this service only. They also set `ProtectHome=tmpfs`, which hides the rest of your home: the binary and the token file are bound back read-only, and the store is the only writable path. In a user unit these settings imply `PrivateUsers=yes`, which needs unprivileged user namespaces. Without user namespaces, set `Environment=MEMCP_DIR=<folder>` instead. That moves the store but does not hide your home.

### Agents

The proxy resolves the project locally, exactly as the stdio server does, and sends it with each request:

```sh
claude mcp add --scope user -e MEMCP_TOKEN=<token> memcp -- memcp -remote http://server:8080/mcp
pi mcp add memcp --exposure direct --env MEMCP_TOKEN=<token> -- memcp -remote http://server:8080/mcp
```

`MEMCP_DIR` is ignored with `-remote`. Use the final `/mcp` URL; the proxy does not follow redirects. If a call fails because the server can't be reached, the proxy returns a tool error rather than retrying, because the call may have been applied. It reconnects on the next call.

### Claude apps

A claude.ai custom connector, usable from the mobile apps, connects from Anthropic's cloud. It therefore needs the server reachable over public HTTPS on port 443. Add it under Customize → Connectors with the `/mcp` URL and its own token in an `X-API-Key` header, since the connector form does not accept `Authorization`. It sends no project header, so it has no current project. It can still select a project with `plan` or `other_project`.
