package main

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gregdel/memcp/internal/resolve"
	"github.com/gregdel/memcp/internal/store"
	"github.com/gregdel/memcp/internal/vpath"
)

func newTestClient(t *testing.T) *mcp.ClientSession {
	t.Helper()
	root := t.TempDir()
	projectRoot := "/work/proj"
	r := &vpath.Resolver{
		Root:        root,
		ProjectRoot: projectRoot,
		ProjectKey:  resolve.Encode(projectRoot),
	}
	st := store.New(r)
	srv := newServer(projectRoot, memoryHandler(st), todoHandler(st), otherProjectHandler(root))

	ctx := context.Background()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	t.Cleanup(func() { _ = ss.Close() })

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "test"}, nil)
	cs, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func callTool(t *testing.T, cs *mcp.ClientSession, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	return callNamedTool(t, cs, "memory", args)
}

func callNamedTool(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      name,
		Arguments: args,
	})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	return res
}

func resultText(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	if len(res.Content) != 1 {
		t.Fatalf("got %d content items, want 1", len(res.Content))
	}
	text, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("content is %T, want *mcp.TextContent", res.Content[0])
	}
	return text.Text
}

func TestServerInstructionsAndTools(t *testing.T) {
	cs := newTestClient(t)
	init := cs.InitializeResult()
	if init == nil {
		t.Fatal("missing initialize result")
	}
	wantInstructions := "Persistent memory shared across sessions and agents. Use the `memory` tool: " +
		"/memories/global for things true across all projects, /memories/project for the current project (/work/proj).\n" +
		"Use the `todo` tool for follow-ups that must survive across sessions."
	if init.Instructions != wantInstructions {
		t.Fatalf("instructions = %q, want %q", init.Instructions, wantInstructions)
	}
	firstLine, _, _ := strings.Cut(init.Instructions, "\n")
	if firstLine != "Persistent memory shared across sessions and agents. Use the `memory` tool: /memories/global for things true across all projects, /memories/project for the current project (/work/proj)." {
		t.Fatalf("first instruction line = %q", firstLine)
	}
	if !strings.Contains(init.Instructions, "/work/proj") {
		t.Fatalf("instructions do not contain project root: %q", init.Instructions)
	}

	list, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(list.Tools) != 3 {
		t.Fatalf("got %d tools, want 3", len(list.Tools))
	}
	tools := make(map[string]*mcp.Tool)
	for _, tool := range list.Tools {
		tools[tool.Name] = tool
	}
	checkToolSchema(t, tools["memory"], "memory", toolDescription,
		[]string{"view", "create", "str_replace", "insert", "delete", "rename"})
	checkToolSchema(t, tools["todo"], "todo", todoDescription, []string{"list", "add", "update", "remove"})
	checkToolSchema(t, tools["other_project"], "other_project", otherProjectDescription,
		[]string{"view", "create", "str_replace", "insert", "delete", "rename", "list", "add", "update", "remove", "projects"})
}

func checkToolSchema(t *testing.T, tool *mcp.Tool, name, description string, wantEnum []string) {
	t.Helper()
	if tool == nil || tool.Name != name {
		t.Fatalf("missing tool %s", name)
	}
	if tool.Description != description {
		t.Fatalf("%s description = %q, want %q", name, tool.Description, description)
	}
	if tool.OutputSchema != nil {
		t.Fatalf("tool has an output schema: %#v", tool.OutputSchema)
	}

	data, err := json.Marshal(tool.InputSchema)
	if err != nil {
		t.Fatalf("marshal input schema: %v", err)
	}
	var schema map[string]any
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatalf("unmarshal input schema: %v", err)
	}
	if schema["type"] != "object" {
		t.Fatalf("schema type = %v, want object", schema["type"])
	}
	required, ok := schema["required"].([]any)
	if !ok || len(required) != 1 || required[0] != "command" {
		t.Fatalf("schema required = %#v, want [command]", schema["required"])
	}
	props, ok := schema["properties"].(map[string]any)
	if !ok {
		t.Fatalf("schema properties = %#v", schema["properties"])
	}
	command, ok := props["command"].(map[string]any)
	if !ok {
		t.Fatalf("command property = %#v", props["command"])
	}
	enum, ok := command["enum"].([]any)
	if !ok {
		t.Fatalf("command enum = %#v", command["enum"])
	}
	if len(enum) != len(wantEnum) {
		t.Fatalf("command enum = %#v, want %#v", enum, wantEnum)
	}
	for i, want := range wantEnum {
		if enum[i] != want {
			t.Fatalf("command enum = %#v, want %#v", enum, wantEnum)
		}
	}
}

func TestToolCommands(t *testing.T) {
	cs := newTestClient(t)

	res := callTool(t, cs, map[string]any{
		"command":   "create",
		"path":      "/memories/project/a.md",
		"file_text": "hello",
	})
	if res.IsError {
		t.Fatalf("create failed: %s", resultText(t, res))
	}
	if got, want := resultText(t, res), "File created successfully at: /memories/project/a.md"; got != want {
		t.Fatalf("create = %q, want %q", got, want)
	}

	res = callTool(t, cs, map[string]any{
		"command":   "create",
		"path":      "/memories/project/a.md",
		"file_text": "again",
	})
	if !res.IsError {
		t.Fatal("create existing did not report an error")
	}
	if got, want := resultText(t, res), "Error: File /memories/project/a.md already exists"; got != want {
		t.Fatalf("create existing = %q, want %q", got, want)
	}

	res = callTool(t, cs, map[string]any{
		"command": "view",
		"path":    "/memories/project/a.md",
	})
	if res.IsError {
		t.Fatalf("view failed: %s", resultText(t, res))
	}
	if got := resultText(t, res); !strings.HasPrefix(got, "Here's the content of /memories/project/a.md with line numbers:\n") {
		t.Fatalf("view = %q", got)
	}

	res = callTool(t, cs, map[string]any{
		"command": "str_replace",
		"path":    "/memories/project/a.md",
		"old_str": "hello",
		"new_str": "world",
	})
	if res.IsError {
		t.Fatalf("str_replace failed: %s", resultText(t, res))
	}
	if got := resultText(t, res); !strings.HasPrefix(got, "The memory file has been edited.\n") {
		t.Fatalf("str_replace = %q", got)
	}

	res = callTool(t, cs, map[string]any{
		"command":     "insert",
		"path":        "/memories/project/a.md",
		"insert_line": 1,
		"insert_text": "more\n",
	})
	if res.IsError {
		t.Fatalf("insert failed: %s", resultText(t, res))
	}
	if got, want := resultText(t, res), "The file /memories/project/a.md has been edited."; got != want {
		t.Fatalf("insert = %q, want %q", got, want)
	}

	res = callTool(t, cs, map[string]any{
		"command":  "rename",
		"old_path": "/memories/project/a.md",
		"new_path": "/memories/global/b.md",
	})
	if res.IsError {
		t.Fatalf("rename failed: %s", resultText(t, res))
	}
	if got, want := resultText(t, res), "Successfully renamed /memories/project/a.md to /memories/global/b.md"; got != want {
		t.Fatalf("rename = %q, want %q", got, want)
	}

	res = callTool(t, cs, map[string]any{
		"command": "view",
		"path":    "/memories",
	})
	if res.IsError {
		t.Fatalf("view root failed: %s", resultText(t, res))
	}
	if got := resultText(t, res); !strings.Contains(got, "(project root: /work/proj)") {
		t.Fatalf("view root = %q", got)
	}

	res = callTool(t, cs, map[string]any{
		"command": "delete",
		"path":    "/memories/global/b.md",
	})
	if res.IsError {
		t.Fatalf("delete failed: %s", resultText(t, res))
	}
	if got, want := resultText(t, res), "Successfully deleted /memories/global/b.md"; got != want {
		t.Fatalf("delete = %q, want %q", got, want)
	}
}

func TestToolErrors(t *testing.T) {
	cs := newTestClient(t)

	res := callTool(t, cs, map[string]any{"command": "view"})
	if !res.IsError {
		t.Fatal("missing path did not report an error")
	}
	if got, want := resultText(t, res), "Error: missing required parameter `path` for command view"; got != want {
		t.Fatalf("missing parameter = %q, want %q", got, want)
	}

	res = callTool(t, cs, map[string]any{"command": "bogus"})
	if !res.IsError {
		t.Fatal("unknown command did not report an error")
	}
	if got, want := resultText(t, res), "Error: unknown command bogus"; got != want {
		t.Fatalf("unknown command = %q, want %q", got, want)
	}

	res = callTool(t, cs, map[string]any{
		"command":   "create",
		"path":      "/memories/global/x.md",
		"file_text": strings.Repeat("x", 70000),
	})
	if !res.IsError {
		t.Fatal("oversized create did not report an error")
	}
	if got, want := resultText(t, res), "Error: content exceeds 65536 bytes; split it into several files"; got != want {
		t.Fatalf("oversized create = %q, want %q", got, want)
	}
}

func TestMissingFileTextAndInsertLine(t *testing.T) {
	cs := newTestClient(t)

	for _, tc := range []struct {
		name string
		args map[string]any
		want string
	}{
		{
			name: "create without file_text",
			args: map[string]any{"command": "create", "path": "/memories/global/a.md"},
			want: "Error: missing required parameter `file_text` for command create",
		},
		{
			name: "insert without insert_line",
			args: map[string]any{"command": "insert", "path": "/memories/global/a.md", "insert_text": "x"},
			want: "Error: missing required parameter `insert_line` for command insert",
		},
		{
			name: "empty path",
			args: map[string]any{"command": "view", "path": ""},
			want: "Error: missing required parameter `path` for command view",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := callTool(t, cs, tc.args)
			if !res.IsError {
				t.Fatal("expected an error result")
			}
			if got := resultText(t, res); got != tc.want {
				t.Fatalf("text = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestTodoToolCommands(t *testing.T) {
	cs := newTestClient(t)
	call := func(args map[string]any) string {
		t.Helper()
		res := callNamedTool(t, cs, "todo", args)
		if res.IsError {
			t.Fatalf("%s failed: %s", args["command"], resultText(t, res))
		}
		return resultText(t, res)
	}

	added := call(map[string]any{"command": "add", "text": "follow up"})
	match := regexp.MustCompile(`^Added ([0-9a-f]{4}) to /memories/project/todo\.md: follow up$`).FindStringSubmatch(added)
	if match == nil {
		t.Fatalf("add = %q", added)
	}
	id := match[1]
	if got, want := call(map[string]any{"command": "update", "id": id, "done": true}), "Updated "+id+" in /memories/project/todo.md: [x] follow up"; got != want {
		t.Fatalf("update = %q, want %q", got, want)
	}
	if got, want := call(map[string]any{"command": "list", "scope": "project", "all": true}), "Todos in /memories/project/todo.md (0 open, 1 done):\n"+id+" [x] follow up"; got != want {
		t.Fatalf("list = %q, want %q", got, want)
	}
	if got, want := call(map[string]any{"command": "remove", "id": id}), "Removed "+id+" from /memories/project/todo.md: follow up"; got != want {
		t.Fatalf("remove = %q, want %q", got, want)
	}
}

func TestTodoToolCaseInsensitiveID(t *testing.T) {
	cs := newTestClient(t)
	res := callTool(t, cs, map[string]any{
		"command":   "create",
		"path":      "/memories/project/todo.md",
		"file_text": "- [ ] before ^abcd\n",
	})
	if res.IsError {
		t.Fatalf("create failed: %s", resultText(t, res))
	}

	res = callNamedTool(t, cs, "todo", map[string]any{"command": "update", "id": "ABCD", "text": "after"})
	if got, want := resultText(t, res), "Updated abcd in /memories/project/todo.md: [ ] after"; res.IsError || got != want {
		t.Fatalf("update = %q (isError %t), want %q", got, res.IsError, want)
	}
	res = callNamedTool(t, cs, "todo", map[string]any{"command": "remove", "id": "AbCd"})
	if got, want := resultText(t, res), "Removed abcd from /memories/project/todo.md: after"; res.IsError || got != want {
		t.Fatalf("remove = %q (isError %t), want %q", got, res.IsError, want)
	}
}

func TestTodoToolErrors(t *testing.T) {
	cs := newTestClient(t)
	for _, tc := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"command": "add"}, "Error: missing required parameter `text` for command add"},
		{map[string]any{"command": "remove"}, "Error: missing required parameter `id` for command remove"},
		{map[string]any{"command": "update", "id": "abcd"}, "Error: missing required parameter `text or done` for command update"},
		{map[string]any{"command": "list", "scope": "bogus"}, "Error: scope must be project or global"},
		{map[string]any{"command": "add", "text": "  "}, "Error: todo text must be a single non-empty line"},
		{map[string]any{"command": "remove", "id": "abcd"}, "Error: no todo with id abcd in /memories/project/todo.md"},
	} {
		res := callNamedTool(t, cs, "todo", tc.args)
		if got := resultText(t, res); !res.IsError || got != tc.want {
			t.Errorf("call %v = %q (isError %t), want %q (isError true)", tc.args, got, res.IsError, tc.want)
		}
	}
}

func TestOtherProjectTool(t *testing.T) {
	cs := newTestClient(t)
	call := func(args map[string]any) *mcp.CallToolResult {
		t.Helper()
		return callNamedTool(t, cs, "other_project", args)
	}
	ok := func(args map[string]any) string {
		t.Helper()
		res := call(args)
		if res.IsError {
			t.Fatalf("%v failed: %s", args, resultText(t, res))
		}
		return resultText(t, res)
	}
	const other = "/work/other"

	if got := ok(map[string]any{"command": "projects"}); got != "No projects in the store." {
		t.Fatalf("projects = %q", got)
	}
	added := ok(map[string]any{"command": "add", "project": other, "text": "from elsewhere"})
	if !strings.HasPrefix(added, "Added ") {
		t.Fatalf("add = %q", added)
	}
	ok(map[string]any{"command": "create", "project": other, "path": "/memories/project/plan.md", "file_text": "plan\n"})
	callTool(t, cs, map[string]any{"command": "create", "path": "/memories/project/own.md", "file_text": "own\n"})
	if got, want := ok(map[string]any{"command": "projects"}), "Projects in the store:\n/work/other\n/work/proj"; got != want {
		t.Fatalf("projects = %q, want %q", got, want)
	}

	// The other project's items are not visible from the current project.
	if got := resultText(t, callNamedTool(t, cs, "todo", map[string]any{"command": "list"})); strings.Contains(got, "from elsewhere") {
		t.Fatalf("current project sees the other project's todo: %q", got)
	}
	if got := ok(map[string]any{"command": "list", "project": other}); !strings.Contains(got, "from elsewhere") {
		t.Fatalf("list = %q", got)
	}
	if got := ok(map[string]any{"command": "view", "project": other, "path": "/memories/project"}); !strings.Contains(got, "/memories/project/plan.md") || strings.Contains(got, "own.md") {
		t.Fatalf("view = %q", got)
	}

	for _, tc := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"command": "list"}, "Error: missing required parameter `project` for command list"},
		{map[string]any{"command": "list", "project": "rel/path"}, "Error: project must be a clean absolute path, got rel/path"},
		{map[string]any{"command": "list", "project": "/a/../b"}, "Error: project must be a clean absolute path, got /a/../b"},
		{map[string]any{"command": "list", "project": other, "scope": "global"}, "Error: scope is not available here; todo commands use the other project's list"},
		{map[string]any{"command": "view", "project": other, "path": "/memories/global"}, "Error: only /memories/project paths are available here, got /memories/global"},
		{map[string]any{"command": "view", "project": other, "path": "/memories"}, "Error: only /memories/project paths are available here, got /memories"},
		{map[string]any{"command": "rename", "project": other, "old_path": "/memories/project/plan.md", "new_path": "/memories/global/plan.md"}, "Error: only /memories/project paths are available here, got /memories/global/plan.md"},
	} {
		res := call(tc.args)
		if got := resultText(t, res); !res.IsError || got != tc.want {
			t.Errorf("call %v = %q (isError %t), want %q (isError true)", tc.args, got, res.IsError, tc.want)
		}
	}
}

func TestVersionString(t *testing.T) {
	if version == "" {
		t.Fatal("version is empty")
	}
	if !strings.HasPrefix(fmt.Sprintf("memcp %s", version), "memcp ") {
		t.Fatal("unexpected version format")
	}
}
