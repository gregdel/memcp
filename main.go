package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gregdel/memcp/internal/resolve"
	"github.com/gregdel/memcp/internal/store"
	"github.com/gregdel/memcp/internal/tokens"
	"github.com/gregdel/memcp/internal/vpath"
)

var version = "dev"

const toolDescription = "Persistent file-based memory that survives across sessions and is shared with other agents. " +
	"Two scopes: `/memories/global/` (user preferences, cross-project conventions, environment facts) and " +
	"`/memories/project/` (this project: decisions and their rationale, non-obvious commands, gotchas, where work stopped). " +
	"Use your judgment: check memory when prior context would help (e.g. at the start of non-trivial work, or when the user " +
	"refers to earlier sessions), and save things a future session would otherwise have to rediscover or ask again. " +
	"Do not store secrets, transient chatter, or anything derivable from the code or git history. " +
	"Keep it organized: descriptive kebab-case `.md` filenames, one topic per file, update or delete stale content instead of " +
	"appending duplicates, and prefer editing an existing file over creating a new one. " +
	"`create` fails if the file exists; use `str_replace`/`insert`, or `delete` first. " +
	"Commands: view, create, str_replace, insert, delete, rename."

const todoDescription = "Persistent todo lists shared across sessions and agents, stored as markdown checklists at " +
	"/memories/project/todo.md (default scope: this project) and /memories/global/todo.md (cross-project). " +
	"Use it for follow-ups that must survive this session, not for step-by-step tracking within a session. " +
	"List project todos when resuming work; mark an item done only after it is verified; remove obsolete items. " +
	"Items are addressed by the id shown by list (e.g. a3f2). Commands: list, add, update, remove."

const searchDescription = "Search memory files in one scope for a literal substring. " +
	"Returns path:line excerpts to open with the `memory` tool's `view` command."

const planDescription = "Plans saved for later, as markdown documents at /memories/project/plans/<name>.md " +
	"(a project) or /memories/global/plans/<name>.md (no project). Use it when the user asks to save, find or resume a plan. " +
	"`project` is a project name or the absolute path of a project's git root; omit it for the current project. " +
	"In a session without a project, run `projects` before saving and ask the user which project the plan belongs to; " +
	"omit `project` only if the user says it belongs to none, which saves it to global plans. " +
	"Use `other_project create_project` to make a named project without a checkout, then `other_project link` or `unlink` in a checkout to bind or unbind it. " +
	"Write a plan so that a later session in that project can act on it without this conversation. " +
	"Delete a plan once it is done or abandoned. Commands: save, list, view, delete, projects."

const otherProjectDescription = "Memory and todos of another project. Use it only when the user explicitly asks you to " +
	"read or change another project's memory or todos; never on your own initiative. " +
	"`project` is a project name or the absolute path of that project's git root (as `projects` lists it, or as the user gives it; " +
	"a new path starts an empty project memory). Within it, `/memories/project/` and the todo commands refer to that " +
	"project, exactly as the `memory` and `todo` tools do for the current one; `/memories/global` is not available here. " +
	"Use `create_project` with a new name even without a checkout, then `link` or `unlink` in a checkout to bind or unbind it. " +
	"Commands: view, create, str_replace, insert, delete, rename (as `memory`); list, add, update, remove (as `todo`); " +
	"create_project, link, unlink; projects (list the projects in the store, no `project` needed)."

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "serve":
			os.Exit(runServe(os.Args[2:]))
		case "token":
			os.Exit(runToken(os.Args[2:]))
		}
	}
	os.Exit(runStdio(os.Args[1:]))
}

func usage(fs *flag.FlagSet) func() {
	return func() {
		fmt.Fprintln(os.Stderr, `memcp: shared agent memory over MCP

Usage:
  memcp [-remote URL]                       stdio server (environment: MEMCP_DIR, MEMCP_PROJECT)
                                            with -remote, a proxy to a shared server (MEMCP_TOKEN)
  memcp serve -listen ADDR -tokens FILE     shared Streamable HTTP server at /mcp (MEMCP_DIR)
  memcp token NAME                          print a new "NAME TOKEN" line for the token file`)
		fs.PrintDefaults()
	}
}

// parseFlags parses args and reports whether the caller should exit, and with
// which status.
func parseFlags(fs *flag.FlagSet, args []string) (exit bool, status int) {
	fs.SetOutput(os.Stderr)
	fs.Usage = usage(fs)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return true, 0
		}
		return true, 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(os.Stderr, "memcp: unexpected arguments: %s\n", strings.Join(fs.Args(), " "))
		return true, 1
	}
	return false, 0
}

func runStdio(args []string) int {
	fs := flag.NewFlagSet("memcp", flag.ContinueOnError)
	showVersion := fs.Bool("version", false, "print version and exit")
	showHelp := fs.Bool("help", false, "print help and exit")
	showHelpShort := fs.Bool("h", false, "print help and exit")
	remote := fs.String("remote", "", "forward to the shared server at this URL (e.g. https://host/mcp)")
	if exit, status := parseFlags(fs, args); exit {
		return status
	}
	if *showHelp || *showHelpShort {
		fs.Usage()
		return 0
	}
	if *showVersion {
		fmt.Printf("memcp %s\n", version)
		return 0
	}

	logger := log.New(os.Stderr, "memcp: ", 0)

	input, err := resolve.ProjectInput(os.Getenv, os.Getwd)
	if err != nil {
		logger.Print(err)
		return 1
	}
	projectRoot, err := resolve.ProjectRoot(input)
	if err != nil {
		logger.Print(err)
		return 1
	}

	var srv *mcp.Server
	if *remote != "" {
		p, err := newProxy(*remote, os.Getenv("MEMCP_TOKEN"), projectRoot)
		if err != nil {
			logger.Print(err)
			return 1
		}
		defer p.close()
		logger.Printf("remote: %s", *remote)
		srv = newServer(projectRoot, p.handler, p.handler, p.handler, p.handler, p.handler)
	} else {
		root, err := resolve.StoreRoot(os.Getenv)
		if err != nil {
			logger.Print(err)
			return 1
		}
		logger.Printf("store root: %s", root)
		srv = newLocalServer(root, projectRoot)
	}
	logger.Printf("project root: %s", projectRoot)

	if err := srv.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		logger.Printf("server: %v", err)
		return 1
	}
	return 0
}

func runToken(args []string) int {
	fs := flag.NewFlagSet("memcp token", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = usage(fs)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() != 1 || !tokens.ValidName(fs.Arg(0)) {
		fmt.Fprintln(os.Stderr, "memcp: usage: memcp token NAME (NAME matches [A-Za-z0-9._-]+)")
		return 2
	}
	token, err := tokens.Generate()
	if err != nil {
		fmt.Fprintf(os.Stderr, "memcp: %v\n", err)
		return 1
	}
	fmt.Printf("%s %s\n", fs.Arg(0), token)
	return 0
}

// newLocalServer resolves the session checkout per call so links take effect
// without a restart or mutation of a resolver shared by concurrent calls.
func newLocalServer(root, projectRoot string) *mcp.Server {
	withCheckout := func(handler func(*store.Store) mcp.ToolHandler) mcp.ToolHandler {
		return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return handler(store.New(vpath.NewResolver(root, projectRoot)))(ctx, req)
		}
	}
	return newServer(projectRoot, withCheckout(memoryHandler), withCheckout(todoHandler),
		planHandler(root, projectRoot), otherProjectHandler(root, projectRoot), withCheckout(searchHandler))
}

// newServer builds the MCP server with a default project. An empty projectRoot
// leaves only the global scope for memory, todo, and search.
func newServer(projectRoot string, memory, todo, plan, other, search mcp.ToolHandler) *mcp.Server {
	instructions := "Persistent memory shared across sessions and agents. Use the `memory` tool: " +
		"/memories/global for things true across all projects, /memories/project for the current project (" +
		projectRoot + ").\nUse the `todo` tool for follow-ups that must survive across sessions."
	if projectRoot == "" {
		instructions = "Persistent memory shared across sessions and agents. This session has no project: " +
			"use the `memory` tool with /memories/global only.\n" +
			"Use the `todo` tool for follow-ups that must survive across sessions; its scope defaults to global.\n" +
			"The `plan` and `other_project` tools can select an explicit project."
	}

	srv := mcp.NewServer(&mcp.Implementation{Name: "memcp", Version: version}, &mcp.ServerOptions{
		Instructions: instructions,
	})
	srv.AddTool(&mcp.Tool{
		Name:        "memory",
		Description: toolDescription,
		InputSchema: memoryInputSchema(),
	}, memory)
	srv.AddTool(&mcp.Tool{
		Name:        "todo",
		Description: todoDescription,
		InputSchema: todoInputSchema(projectRoot != ""),
	}, todo)
	srv.AddTool(&mcp.Tool{
		Name:        "plan",
		Description: planDescription,
		InputSchema: planInputSchema(),
	}, plan)
	srv.AddTool(&mcp.Tool{
		Name:        "other_project",
		Description: otherProjectDescription,
		InputSchema: otherProjectInputSchema(),
	}, other)
	srv.AddTool(&mcp.Tool{
		Name:        "search",
		Description: searchDescription,
		InputSchema: searchInputSchema(projectRoot != ""),
	}, search)
	return srv
}

func memoryInputSchema() *jsonschema.Schema {
	minItems := 2
	maxItems := 2
	return &jsonschema.Schema{
		Type:     "object",
		Required: []string{"command"},
		Properties: map[string]*jsonschema.Schema{
			"command": {
				Type:        "string",
				Description: "Command to run",
				Enum: []any{
					"view", "create", "str_replace", "insert", "delete", "rename",
				},
			},
			"path": {
				Type:        "string",
				Description: "Virtual path under /memories",
			},
			"view_range": {
				Type:        "array",
				Description: "[start, end], 1-based; end -1 means end of file",
				Items:       &jsonschema.Schema{Type: "integer"},
				MinItems:    &minItems,
				MaxItems:    &maxItems,
			},
			"file_text": {
				Type:        "string",
				Description: "File content for create",
			},
			"old_str": {
				Type:        "string",
				Description: "Text to replace (must appear exactly once)",
			},
			"new_str": {
				Type:        "string",
				Description: "Replacement text; omit to delete old_str",
			},
			"insert_line": {
				Type:        "integer",
				Description: "Line after which to insert; 0 inserts at the beginning",
			},
			"insert_text": {
				Type:        "string",
				Description: "Text to insert",
			},
			"old_path": {
				Type:        "string",
				Description: "Virtual source path for rename",
			},
			"new_path": {
				Type:        "string",
				Description: "Virtual destination path for rename",
			},
		},
	}
}

type memoryInput struct {
	Command    *string `json:"command"`
	Path       *string `json:"path"`
	ViewRange  *[]int  `json:"view_range"`
	FileText   *string `json:"file_text"`
	OldStr     *string `json:"old_str"`
	NewStr     *string `json:"new_str"`
	InsertLine *int    `json:"insert_line"`
	InsertText *string `json:"insert_text"`
	OldPath    *string `json:"old_path"`
	NewPath    *string `json:"new_path"`
}

func memoryHandler(st *store.Store) mcp.ToolHandler {
	return func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var in memoryInput
		if len(req.Params.Arguments) > 0 {
			if err := json.Unmarshal(req.Params.Arguments, &in); err != nil {
				return nil, fmt.Errorf("invalid arguments: %w", err)
			}
		}

		command := ""
		if in.Command != nil {
			command = *in.Command
		}
		text, err := dispatch(st, command, &in)
		if err != nil {
			return toolResult(err.Error(), true), nil
		}
		return toolResult(text, false), nil
	}
}

func dispatch(st *store.Store, command string, in *memoryInput) (string, error) {
	switch command {
	case "view":
		path, err := requiredString(in.Path, "path", command, true)
		if err != nil {
			return "", err
		}
		var viewRange []int
		if in.ViewRange != nil {
			viewRange = *in.ViewRange
		}
		return st.View(path, viewRange)
	case "create":
		path, err := requiredString(in.Path, "path", command, true)
		if err != nil {
			return "", err
		}
		fileText, err := requiredString(in.FileText, "file_text", command, false)
		if err != nil {
			return "", err
		}
		return st.Create(path, fileText)
	case "str_replace":
		path, err := requiredString(in.Path, "path", command, true)
		if err != nil {
			return "", err
		}
		oldStr, err := requiredString(in.OldStr, "old_str", command, false)
		if err != nil {
			return "", err
		}
		newStr := ""
		if in.NewStr != nil {
			newStr = *in.NewStr
		}
		return st.StrReplace(path, oldStr, newStr)
	case "insert":
		path, err := requiredString(in.Path, "path", command, true)
		if err != nil {
			return "", err
		}
		if in.InsertLine == nil {
			return "", missingParameter("insert_line", command)
		}
		insertText, err := requiredString(in.InsertText, "insert_text", command, false)
		if err != nil {
			return "", err
		}
		return st.Insert(path, *in.InsertLine, insertText)
	case "delete":
		path, err := requiredString(in.Path, "path", command, true)
		if err != nil {
			return "", err
		}
		return st.Delete(path)
	case "rename":
		oldPath, err := requiredString(in.OldPath, "old_path", command, true)
		if err != nil {
			return "", err
		}
		newPath, err := requiredString(in.NewPath, "new_path", command, true)
		if err != nil {
			return "", err
		}
		return st.Rename(oldPath, newPath)
	default:
		return "", fmt.Errorf("Error: unknown command %s", command)
	}
}

func todoInputSchema(hasProject bool) *jsonschema.Schema {
	defaultScope := json.RawMessage(`"project"`)
	if !hasProject {
		defaultScope = json.RawMessage(`"global"`)
	}
	return &jsonschema.Schema{
		Type:     "object",
		Required: []string{"command"},
		Properties: map[string]*jsonschema.Schema{
			"command": {
				Type:        "string",
				Description: "Command to run",
				Enum:        []any{"list", "add", "update", "remove"},
			},
			"scope": {
				Type:        "string",
				Description: "Todo list scope",
				Enum:        []any{"project", "global"},
				Default:     defaultScope,
			},
			"text": {
				Type:        "string",
				Description: "Todo text; required for add, optional for update",
			},
			"id": {
				Type:        "string",
				Description: "Todo id; required for update and remove",
			},
			"done": {
				Type:        "boolean",
				Description: "For update: true marks done, false reopens",
			},
			"all": {
				Type:        "boolean",
				Description: "For list: include done items",
				Default:     json.RawMessage(`false`),
			},
		},
	}
}

type todoInput struct {
	Command *string `json:"command"`
	Scope   *string `json:"scope"`
	Text    *string `json:"text"`
	ID      *string `json:"id"`
	Done    *bool   `json:"done"`
	All     *bool   `json:"all"`
}

func todoHandler(st *store.Store) mcp.ToolHandler {
	return func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var in todoInput
		if len(req.Params.Arguments) > 0 {
			if err := json.Unmarshal(req.Params.Arguments, &in); err != nil {
				return nil, fmt.Errorf("invalid arguments: %w", err)
			}
		}

		command := ""
		if in.Command != nil {
			command = *in.Command
		}
		text, err := dispatchTodo(st, command, &in)
		if err != nil {
			return toolResult(err.Error(), true), nil
		}
		return toolResult(text, false), nil
	}
}

func dispatchTodo(st *store.Store, command string, in *todoInput) (string, error) {
	scope := "project"
	if !st.R.HasProject() {
		scope = "global"
	}
	if in.Scope != nil {
		scope = *in.Scope
	}
	switch command {
	case "list":
		return st.TodoList(scope, in.All != nil && *in.All)
	case "add":
		text, err := requiredString(in.Text, "text", command, false)
		if err != nil {
			return "", err
		}
		return st.TodoAdd(scope, text)
	case "update", "remove":
		id, err := requiredString(in.ID, "id", command, true)
		if err != nil {
			return "", err
		}
		id = strings.ToLower(id)
		if command == "remove" {
			return st.TodoRemove(scope, id)
		}
		if in.Text == nil && in.Done == nil {
			return "", missingParameter("text or done", command)
		}
		return st.TodoUpdate(scope, id, in.Text, in.Done)
	default:
		return "", fmt.Errorf("Error: unknown command %s", command)
	}
}

func searchInputSchema(hasProject bool) *jsonschema.Schema {
	defaultScope := json.RawMessage(`"project"`)
	if !hasProject {
		defaultScope = json.RawMessage(`"global"`)
	}
	minLength := 1
	return &jsonschema.Schema{
		Type:     "object",
		Required: []string{"query"},
		Properties: map[string]*jsonschema.Schema{
			"query": {
				Type:        "string",
				Description: "Literal substring to find",
				MinLength:   &minLength,
			},
			"scope": {
				Type:        "string",
				Description: "Memory scope to search",
				Enum:        []any{"project", "global"},
				Default:     defaultScope,
			},
			"ignore_case": {
				Type:        "boolean",
				Description: "Match without regard to case",
				Default:     json.RawMessage(`false`),
			},
		},
	}
}

type searchInput struct {
	Query      *string `json:"query"`
	Scope      *string `json:"scope"`
	IgnoreCase *bool   `json:"ignore_case"`
}

func searchHandler(st *store.Store) mcp.ToolHandler {
	return func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var in searchInput
		if len(req.Params.Arguments) > 0 {
			if err := json.Unmarshal(req.Params.Arguments, &in); err != nil {
				return nil, fmt.Errorf("invalid arguments: %w", err)
			}
		}
		text, err := dispatchSearch(st, &in)
		if err != nil {
			return toolResult(err.Error(), true), nil
		}
		return toolResult(text, false), nil
	}
}

func dispatchSearch(st *store.Store, in *searchInput) (string, error) {
	query, err := requiredString(in.Query, "query", "search", true)
	if err != nil {
		return "", err
	}
	scope := "project"
	if !st.R.HasProject() {
		scope = "global"
	}
	if in.Scope != nil {
		scope = *in.Scope
	}
	return st.Search(scope, query, in.IgnoreCase != nil && *in.IgnoreCase)
}

func otherProjectInputSchema() *jsonschema.Schema {
	schema := memoryInputSchema()
	schema.Properties["command"].Enum = []any{
		"view", "create", "str_replace", "insert", "delete", "rename",
		"list", "add", "update", "remove", "projects", "create_project", "link", "unlink",
	}
	schema.Properties["project"] = &jsonschema.Schema{
		Type:        "string",
		Description: "Project name or absolute git root path; a new name for create_project; omit for projects",
	}
	for name, prop := range todoInputSchema(true).Properties {
		if name != "command" && name != "scope" {
			schema.Properties[name] = prop
		}
	}
	return schema
}

func otherProjectHandler(root, projectRoot string) mcp.ToolHandler {
	return func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var mem memoryInput
		var todo todoInput
		var target struct {
			Project *string `json:"project"`
		}
		if len(req.Params.Arguments) > 0 {
			for _, v := range []any{&mem, &todo, &target} {
				if err := json.Unmarshal(req.Params.Arguments, v); err != nil {
					return nil, fmt.Errorf("invalid arguments: %w", err)
				}
			}
		}
		text, err := dispatchOtherProject(root, projectRoot, target.Project, &mem, &todo)
		if err != nil {
			return toolResult(err.Error(), true), nil
		}
		return toolResult(text, false), nil
	}
}

func dispatchOtherProject(root, checkout string, project *string, mem *memoryInput, todo *todoInput) (string, error) {
	command := ""
	if mem.Command != nil {
		command = *mem.Command
	}
	session := store.New(&vpath.Resolver{Root: root})
	if command == "projects" {
		return session.Projects()
	}
	selector, err := requiredString(project, "project", command, true)
	if err != nil {
		return "", err
	}
	switch command {
	case "create_project":
		return session.CreateProject(selector)
	case "link", "unlink":
		return session.LinkProject(checkout, selector, command == "unlink")
	}
	st, err := store.OpenProject(root, selector)
	if err != nil {
		return "", err
	}
	switch command {
	case "list", "add", "update", "remove":
		if todo.Scope != nil && *todo.Scope != "project" {
			return "", errors.New("Error: scope is not available here; todo commands use the other project's list")
		}
		todo.Scope = nil
		return dispatchTodo(st, command, todo)
	}
	for _, p := range []*string{mem.Path, mem.OldPath, mem.NewPath} {
		if p == nil || *p == "" {
			continue
		}
		t, err := st.R.Resolve(*p)
		if err != nil {
			return "", err
		}
		if t.Scope != vpath.ScopeProject {
			return "", fmt.Errorf("Error: only /memories/project paths are available here, got %s", *p)
		}
	}
	return dispatch(st, command, mem)
}

func planInputSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Type:     "object",
		Required: []string{"command"},
		Properties: map[string]*jsonschema.Schema{
			"command": {
				Type:        "string",
				Description: "Command to run",
				Enum:        []any{"save", "list", "view", "delete", "projects"},
			},
			"project": {
				Type:        "string",
				Description: "Project name or absolute git root path; omit for the current project, or for global plans in a session without a project",
			},
			"name": {
				Type:        "string",
				Description: "Plan name or filename from list, e.g. sync-rework or sync-rework.md; required for save, view and delete",
			},
			"text": {
				Type:        "string",
				Description: "Plan content in markdown, for save",
			},
			"overwrite": {
				Type:        "boolean",
				Description: "For save: replace an existing plan",
				Default:     json.RawMessage(`false`),
			},
			"view_range": memoryInputSchema().Properties["view_range"],
		},
	}
}

type planInput struct {
	Command   *string `json:"command"`
	Project   *string `json:"project"`
	Name      *string `json:"name"`
	Text      *string `json:"text"`
	Overwrite *bool   `json:"overwrite"`
	ViewRange *[]int  `json:"view_range"`
}

func planHandler(root, projectRoot string) mcp.ToolHandler {
	return func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var in planInput
		if len(req.Params.Arguments) > 0 {
			if err := json.Unmarshal(req.Params.Arguments, &in); err != nil {
				return nil, fmt.Errorf("invalid arguments: %w", err)
			}
		}
		text, err := dispatchPlan(root, projectRoot, &in)
		if err != nil {
			return toolResult(err.Error(), true), nil
		}
		return toolResult(text, false), nil
	}
}

func dispatchPlan(root, checkout string, in *planInput) (string, error) {
	command := ""
	if in.Command != nil {
		command = *in.Command
	}
	if command == "projects" {
		return store.New(&vpath.Resolver{Root: root}).Projects()
	}
	var st *store.Store
	if in.Project != nil {
		var err error
		st, err = store.OpenProject(root, *in.Project)
		if err != nil {
			return "", err
		}
	} else {
		st = store.New(vpath.NewResolver(root, checkout))
	}
	scope := "project"
	if !st.R.HasProject() {
		scope = "global"
	}
	switch command {
	case "list":
		return st.PlanList(scope)
	case "save", "view", "delete":
	default:
		return "", fmt.Errorf("Error: unknown command %s", command)
	}
	name, err := requiredString(in.Name, "name", command, true)
	if err != nil {
		return "", err
	}
	switch command {
	case "save":
		text, err := requiredString(in.Text, "text", command, false)
		if err != nil {
			return "", err
		}
		return st.PlanSave(scope, name, text, in.Overwrite != nil && *in.Overwrite)
	case "view":
		var viewRange []int
		if in.ViewRange != nil {
			viewRange = *in.ViewRange
		}
		return st.PlanView(scope, name, viewRange)
	default:
		return st.PlanDelete(scope, name)
	}
}

func requiredString(value *string, name, command string, nonEmpty bool) (string, error) {
	if value == nil || (nonEmpty && *value == "") {
		return "", missingParameter(name, command)
	}
	return *value, nil
}

func missingParameter(name, command string) error {
	return fmt.Errorf("Error: missing required parameter `%s` for command %s", name, command)
}

func toolResult(text string, isError bool) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: text}},
		IsError: isError,
	}
}
