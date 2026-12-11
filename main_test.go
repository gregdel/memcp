package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gregdel/memcp/internal/resolve"
	"github.com/gregdel/memcp/internal/vpath"
)

func newTestClient(t *testing.T) *mcp.ClientSession {
	t.Helper()
	return newTestClientFor(t, t.TempDir(), "/work/proj")
}

// newTestClientFor connects to a server on store root for projectRoot; an
// empty projectRoot means a session without a project.
func newTestClientFor(t *testing.T, root, projectRoot string) *mcp.ClientSession {
	t.Helper()
	srv := newLocalServer(root, projectRoot)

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
	if len(list.Tools) != 5 {
		t.Fatalf("got %d tools, want 5", len(list.Tools))
	}
	tools := make(map[string]*mcp.Tool)
	for _, tool := range list.Tools {
		tools[tool.Name] = tool
	}
	checkToolSchema(t, tools["memory"], "memory", toolDescription,
		[]string{"view", "create", "str_replace", "insert", "delete", "rename"})
	checkToolSchema(t, tools["todo"], "todo", todoDescription, []string{"list", "add", "update", "remove"})
	checkToolSchema(t, tools["plan"], "plan", planDescription, []string{"save", "list", "view", "delete", "projects"})
	checkToolSchema(t, tools["other_project"], "other_project", otherProjectDescription,
		[]string{"view", "create", "str_replace", "insert", "delete", "rename", "list", "add", "update", "remove", "projects", "create_project", "link", "unlink"})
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

func TestSearchTool(t *testing.T) {
	root := t.TempDir()
	for _, tc := range []struct{ project, scope string }{
		{"/work/proj", "project"},
		{"", "global"},
	} {
		t.Run(tc.scope, func(t *testing.T) {
			cs := newTestClientFor(t, root, tc.project)
			path := "/memories/" + tc.scope + "/note.md"
			mustOK(t, callTool(t, cs, map[string]any{
				"command": "create", "path": path, "file_text": "first\nA Needle",
			}))
			res := callNamedTool(t, cs, "search", map[string]any{"query": "needle", "ignore_case": true})
			want := fmt.Sprintf("Found 1 matches for \"needle\" in /memories/%s:\n%s:2: A Needle", tc.scope, path)
			if got := resultText(t, res); res.IsError || got != want {
				t.Fatalf("search: got %q (error=%t), want %q", got, res.IsError, want)
			}
			for _, tc := range []struct {
				args map[string]any
				want string
			}{
				{map[string]any{}, "Error: missing required parameter `query` for command search"},
				{map[string]any{"query": ""}, "Error: missing required parameter `query` for command search"},
				{map[string]any{"query": "needle", "scope": "other"}, "Error: scope must be project or global"},
			} {
				res := callNamedTool(t, cs, "search", tc.args)
				if got := resultText(t, res); !res.IsError || got != tc.want {
					t.Errorf("search(%v): got %q (error=%t), want error %q", tc.args, got, res.IsError, tc.want)
				}
			}
			if tc.project == "" {
				res := callNamedTool(t, cs, "search", map[string]any{"query": "needle", "scope": "project"})
				if got := resultText(t, res); !res.IsError || got != vpath.ErrNoProject.Error() {
					t.Fatalf("search project without project: got %q (error=%t)", got, res.IsError)
				}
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
		{map[string]any{"command": "list", "project": "rel/path"}, "Error: project must be a clean absolute path or a valid project name, got rel/path"},
		{map[string]any{"command": "list", "project": "/a/../b"}, "Error: project must be a clean absolute path or a valid project name, got /a/../b"},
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

func TestPlanTool(t *testing.T) {
	root := t.TempDir()
	cs := newTestClientFor(t, root, "/work/proj")
	phone := newTestClientFor(t, root, "")
	call := func(cs *mcp.ClientSession, args map[string]any) string {
		t.Helper()
		res := callNamedTool(t, cs, "plan", args)
		if res.IsError {
			t.Fatalf("%v failed: %s", args, resultText(t, res))
		}
		return resultText(t, res)
	}

	if got, want := call(cs, map[string]any{"command": "list"}), "No plans in /memories/project/plans."; got != want {
		t.Fatalf("list = %q, want %q", got, want)
	}
	if got, want := call(cs, map[string]any{"command": "save", "name": "rework", "text": "# Rework sync\n\nSteps\n"}), "Saved plan at /memories/project/plans/rework.md"; got != want {
		t.Fatalf("save = %q, want %q", got, want)
	}

	// Without a project, plans go to global unless a project is named.
	if got, want := call(phone, map[string]any{"command": "projects"}), "Projects in the store:\n/work/proj"; got != want {
		t.Fatalf("projects = %q, want %q", got, want)
	}
	call(phone, map[string]any{"command": "save", "name": "idea.md", "text": "Someday\n"})
	call(phone, map[string]any{"command": "save", "project": "/work/proj", "name": "from-phone", "text": "## Phone plan\n"})
	if got, want := call(phone, map[string]any{"command": "list"}), "Plans in /memories/global/plans (1):\nidea.md\tSomeday"; got != want {
		t.Fatalf("global list = %q, want %q", got, want)
	}
	if got, want := call(cs, map[string]any{"command": "list"}), "Plans in /memories/project/plans (2):\nfrom-phone.md\tPhone plan\nrework.md\tRework sync"; got != want {
		t.Fatalf("project list = %q, want %q", got, want)
	}
	if got := call(cs, map[string]any{"command": "view", "name": "from-phone"}); !strings.Contains(got, "## Phone plan") {
		t.Fatalf("view = %q", got)
	}

	res := callNamedTool(t, cs, "plan", map[string]any{"command": "save", "name": "rework", "text": "v2\n"})
	if got, want := resultText(t, res), "Error: plan /memories/project/plans/rework.md already exists; pass overwrite: true to replace it"; !res.IsError || got != want {
		t.Fatalf("save existing = %q (isError %t), want %q", got, res.IsError, want)
	}
	call(cs, map[string]any{"command": "save", "name": "rework", "text": "v2\n", "overwrite": true})
	if got := call(cs, map[string]any{"command": "view", "name": "rework"}); !strings.Contains(got, "v2") {
		t.Fatalf("view after overwrite = %q", got)
	}
	call(cs, map[string]any{"command": "save", "name": "long", "text": "one\ntwo\nthree\n"})
	if got, want := call(cs, map[string]any{"command": "view", "name": "long", "view_range": []int{2, 2}}), "Here's the content of /memories/project/plans/long.md with line numbers:\n     2\ttwo"; got != want {
		t.Fatalf("view range = %q, want %q", got, want)
	}
	callTool(t, cs, map[string]any{"command": "create", "path": "/memories/project/plans/dir.md/x.md", "file_text": "x\n"})
	if got := call(cs, map[string]any{"command": "list"}); strings.Contains(got, "dir") {
		t.Fatalf("list includes a directory: %q", got)
	}
	if got, want := call(cs, map[string]any{"command": "delete", "name": "rework"}), "Successfully deleted /memories/project/plans/rework.md"; got != want {
		t.Fatalf("delete = %q, want %q", got, want)
	}

	for _, tc := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"command": "view"}, "Error: missing required parameter `name` for command view"},
		{map[string]any{"command": "save", "name": "x"}, "Error: missing required parameter `text` for command save"},
		{map[string]any{"command": "view", "name": "../x"}, `Error: invalid plan name "../x"; use letters, digits, '.', '_' and '-', e.g. sync-rework`},
		{map[string]any{"command": "list", "project": "rel"}, "Error: unknown project rel; create it with create_project"},
		{map[string]any{"command": "view", "name": "gone"}, "The path /memories/project/plans/gone.md does not exist. Please provide a valid path."},
		{map[string]any{"command": "bogus"}, "Error: unknown command bogus"},
		{map[string]any{}, "Error: unknown command "},
		{map[string]any{"command": "save", "name": "dir", "text": "x", "overwrite": true}, "Error: /memories/project/plans/dir.md is not a plan file"},
		{map[string]any{"command": "delete", "name": "dir"}, "Error: /memories/project/plans/dir.md is not a plan file"},
	} {
		res := callNamedTool(t, cs, "plan", tc.args)
		if got := resultText(t, res); !res.IsError || got != tc.want {
			t.Errorf("call %v = %q (isError %t), want %q (isError true)", tc.args, got, res.IsError, tc.want)
		}
	}
	res = callTool(t, cs, map[string]any{"command": "view", "path": "/memories/project/plans/dir.md/x.md"})
	if res.IsError {
		t.Fatalf("plan delete did not preserve the note: %s", resultText(t, res))
	}
}

func TestNamedProjectInExistingSession(t *testing.T) {
	root := t.TempDir()
	const checkout, name = "/work/checkout", "ideas"
	phone := newTestClientFor(t, root, "")
	cs := newTestClientFor(t, root, checkout)
	ok := func(cs *mcp.ClientSession, tool string, args map[string]any) string {
		t.Helper()
		return resultText(t, mustOK(t, callNamedTool(t, cs, tool, args)))
	}
	const path = "/memories/project/note.md"
	view := map[string]any{"command": "view", "path": path}
	if res := callTool(t, cs, view); !res.IsError {
		t.Fatal("checkout had a note before linking")
	}
	unknown := callNamedTool(t, phone, "other_project", map[string]any{"command": "list", "project": name})
	if got := resultText(t, unknown); !unknown.IsError || got != "Error: unknown project ideas; create it with create_project" {
		t.Fatalf("select unknown project: %q, isError=%t", got, unknown.IsError)
	}
	ok(phone, "other_project", map[string]any{"command": "create_project", "project": name})
	ok(phone, "other_project", map[string]any{"command": "create", "project": name, "path": path, "file_text": "phone note"})
	ok(phone, "other_project", map[string]any{"command": "add", "project": name, "text": "phone todo"})
	ok(phone, "plan", map[string]any{"command": "save", "project": name, "name": "first", "text": "phone plan"})
	if got := ok(phone, "plan", map[string]any{"command": "projects"}); got != "Projects in the store:\nideas (no paths)" {
		t.Fatalf("projects: %q", got)
	}
	if res := callTool(t, cs, view); !res.IsError {
		t.Fatal("checkout was automatically linked to the named project")
	}
	ok(cs, "other_project", map[string]any{"command": "link", "project": name})
	if got := ok(cs, "memory", view); !strings.Contains(got, "phone note") {
		t.Fatalf("next call did not see linked memory: %q", got)
	}

	// All default-project tools in this already-open session use the link,
	// including when MCP processes calls concurrently.
	var wg sync.WaitGroup
	for _, tc := range []struct {
		tool, want string
		args       map[string]any
	}{
		{"memory", "phone note", view},
		{"todo", "phone todo", map[string]any{"command": "list"}},
		{"plan", "phone plan", map[string]any{"command": "list"}},
		{"search", "phone note", map[string]any{"query": "phone note"}},
	} {
		wg.Go(func() {
			res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tc.tool, Arguments: tc.args})
			if err != nil {
				t.Errorf("%s: %v", tc.tool, err)
				return
			}
			if len(res.Content) != 1 {
				t.Errorf("%s: got %d content items", tc.tool, len(res.Content))
				return
			}
			text, _ := res.Content[0].(*mcp.TextContent)
			if res.IsError || text == nil || !strings.Contains(text.Text, tc.want) {
				t.Errorf("%s: got %+v, want %q", tc.tool, text, tc.want)
			}
		})
	}
	wg.Wait()

	if got := ok(phone, "other_project", map[string]any{"command": "view", "project": checkout, "path": path}); !strings.Contains(got, "phone note") {
		t.Fatalf("other_project via alias: %q", got)
	}
	if got := ok(phone, "plan", map[string]any{"command": "list", "project": checkout}); !strings.Contains(got, "phone plan") {
		t.Fatalf("plan via alias: %q", got)
	}
	ok(cs, "memory", map[string]any{"command": "create", "path": "/memories/project/second.md", "file_text": "checkout note"})
	for _, path := range []string{filepath.Join(root, "projects", name, ".path"), filepath.Join(root, "projects", resolve.Encode(checkout))} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("%s should not exist: %v", path, err)
		}
	}
	ok(cs, "other_project", map[string]any{"command": "unlink", "project": name})
	if res := callTool(t, cs, view); !res.IsError {
		t.Fatal("checkout still sees target memory after unlink")
	}
	if got := ok(phone, "other_project", map[string]any{"command": "view", "project": name, "path": path}); !strings.Contains(got, "phone note") {
		t.Fatalf("unlink removed target memory: %q", got)
	}
}

func TestInvalidAliasesDoNotBlockGlobalScope(t *testing.T) {
	root := t.TempDir()
	const checkout = "/work/fresh"
	junk := filepath.Join(root, "projects", "junk")
	if err := os.MkdirAll(junk, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(junk, ".paths"), []byte("relative\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cs := newTestClientFor(t, root, checkout)
	mustOK(t, callTool(t, cs, map[string]any{"command": "view", "path": "/memories/global"}))
	mustOK(t, callTool(t, cs, map[string]any{"command": "create", "path": "/memories/global/note.md", "file_text": "global note"}))
	res := mustOK(t, callTool(t, cs, map[string]any{"command": "view", "path": "/memories"}))
	if got := resultText(t, res); !strings.Contains(got, "/memories/global/note.md") || strings.Contains(got, "/memories/project") {
		t.Errorf("root listing with unresolved project: %q", got)
	}
	mustOK(t, callNamedTool(t, cs, "todo", map[string]any{"command": "add", "scope": "global", "text": "global todo"}))
	for _, tool := range []string{"other_project", "plan"} {
		res := mustOK(t, callNamedTool(t, cs, tool, map[string]any{"command": "projects"}))
		if got := resultText(t, res); got != "Projects in the store:\njunk (invalid .paths)" {
			t.Errorf("%s projects = %q", tool, got)
		}
	}
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"memory", map[string]any{"command": "create", "path": "/memories/project/note.md", "file_text": "project note"}},
		{"todo", map[string]any{"command": "list"}},
		{"plan", map[string]any{"command": "list"}},
	} {
		res := callNamedTool(t, cs, tc.tool, tc.args)
		if got := resultText(t, res); !res.IsError || got != "Error: invalid project metadata for junk (.paths)" {
			t.Errorf("%s = %q, isError=%t", tc.tool, got, res.IsError)
		}
	}
	if _, err := os.Lstat(filepath.Join(root, "projects", resolve.Encode(checkout))); !os.IsNotExist(err) {
		t.Fatalf("checkout unexpectedly has its own directory: %v", err)
	}
}

func TestPlanListedNamesRoundTrip(t *testing.T) {
	cs := newTestClient(t)
	call := func(args map[string]any) string {
		t.Helper()
		return resultText(t, mustOK(t, callNamedTool(t, cs, "plan", args)))
	}
	call(map[string]any{"command": "save", "name": "sync", "text": "Original"})
	call(map[string]any{"command": "save", "name": "sync.md.md", "text": "Separate plan"})
	list := call(map[string]any{"command": "list"})
	for _, row := range []string{"sync.md\tOriginal", "sync.md.md\tSeparate plan"} {
		if !strings.Contains(list, "\n"+row) {
			t.Fatalf("list missing %q: %s", row, list)
		}
	}
	for _, row := range strings.Split(list, "\n")[1:] {
		name, title, _ := strings.Cut(row, "\t")
		if got := call(map[string]any{"command": "view", "name": name}); !strings.HasSuffix(got, "\t"+title) {
			t.Fatalf("view using %q: %s", name, got)
		}
		if got := call(map[string]any{"command": "delete", "name": name}); !strings.HasSuffix(got, "/"+name) {
			t.Fatalf("delete using %q: %s", name, got)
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
