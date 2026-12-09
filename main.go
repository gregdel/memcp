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

func main() {
	fs := flag.NewFlagSet("memcp", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	showVersion := fs.Bool("version", false, "print version and exit")
	showHelp := fs.Bool("help", false, "print help and exit")
	showHelpShort := fs.Bool("h", false, "print help and exit")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "memcp: shared agent memory over MCP (environment: MEMCP_DIR, MEMCP_PROJECT)")
		fs.PrintDefaults()
	}

	if err := fs.Parse(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		os.Exit(2)
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(os.Stderr, "memcp: unexpected arguments: %s\n", strings.Join(fs.Args(), " "))
		os.Exit(1)
	}
	if *showHelp || *showHelpShort {
		fs.Usage()
		return
	}
	if *showVersion {
		fmt.Printf("memcp %s\n", version)
		return
	}

	logger := log.New(os.Stderr, "memcp: ", 0)
	fatal := func(err error) {
		logger.Print(err)
		os.Exit(1)
	}

	root, err := resolve.StoreRoot(os.Getenv)
	if err != nil {
		fatal(err)
	}
	input, err := resolve.ProjectInput(os.Getenv, os.Getwd)
	if err != nil {
		fatal(err)
	}
	projectRoot, err := resolve.ProjectRoot(input)
	if err != nil {
		fatal(err)
	}

	logger.Printf("store root: %s", root)
	logger.Printf("project root: %s", projectRoot)

	r := &vpath.Resolver{
		Root:        root,
		ProjectRoot: projectRoot,
		ProjectKey:  resolve.Encode(projectRoot),
	}
	srv := newServer(store.New(r), projectRoot)
	if err := srv.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		logger.Printf("server: %v", err)
		os.Exit(1)
	}
}

func newServer(st *store.Store, projectRoot string) *mcp.Server {
	instructions := "Persistent memory shared across sessions and agents. Use the `memory` tool: " +
		"/memories/global for things true across all projects, /memories/project for the current project (" +
		projectRoot + ").\nUse the `todo` tool for follow-ups that must survive across sessions."

	srv := mcp.NewServer(&mcp.Implementation{Name: "memcp", Version: version}, &mcp.ServerOptions{
		Instructions: instructions,
	})
	srv.AddTool(&mcp.Tool{
		Name:        "memory",
		Description: toolDescription,
		InputSchema: memoryInputSchema(),
	}, memoryHandler(st))
	srv.AddTool(&mcp.Tool{
		Name:        "todo",
		Description: todoDescription,
		InputSchema: todoInputSchema(),
	}, todoHandler(st))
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

func todoInputSchema() *jsonschema.Schema {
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
				Default:     json.RawMessage(`"project"`),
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
