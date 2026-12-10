package mcp

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/parabol123654/velo/internal/client"
	"github.com/parabol123654/velo/internal/db"
	"github.com/parabol123654/velo/internal/version"
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type toolContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type toolResult struct {
	Content []toolContent `json:"content"`
	IsError bool          `json:"isError,omitempty"`
}

// ServeStdio serves MCP over in and out. delete_issue is offered only when
// allowDelete is set: deletion is permanent, and an agent can be steered by
// text it reads (a prompt injection in an issue or comment).
func ServeStdio(in io.Reader, out io.Writer, api *client.Client, allowDelete bool) error {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(out)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		// JSON-RPC: text that is not JSON is a parse error, and JSON that is
		// not a request object (a number, an array, a wrong field type) an
		// invalid request; both are answered with a null id.
		var req rpcRequest
		if !json.Valid([]byte(line)) || line[0] != '{' || json.Unmarshal([]byte(line), &req) != nil || !validID(req.ID) {
			e := &rpcError{Code: -32700, Message: "parse error"}
			if json.Valid([]byte(line)) {
				e = &rpcError{Code: -32600, Message: "invalid request"}
			}
			if err := enc.Encode(rpcResponse{JSONRPC: "2.0", Error: e}); err != nil {
				return err
			}
			continue
		}
		// JSON-RPC notifications omit ID and must not receive a response.
		if len(req.ID) == 0 || string(req.ID) == "null" {
			continue
		}
		resp := handleRequest(req, api, allowDelete)
		if err := enc.Encode(resp); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func handleRequest(req rpcRequest, api *client.Client, allowDelete bool) rpcResponse {
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": negotiateVersion(p.ProtocolVersion),
				"capabilities": map[string]any{
					"tools":     map[string]any{},
					"resources": map[string]any{},
					"prompts":   map[string]any{},
				},
				"serverInfo": map[string]any{
					"name":    "velo-mcp",
					"version": version.Version,
				},
			},
		}
	case "ping":
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}
	case "resources/list":
		list, err := listResources(api)
		if err != nil {
			return rpcErr(req, -32603, err.Error())
		}
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"resources": list}}
	case "resources/templates/list":
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"resourceTemplates": resourceTemplates()}}
	case "resources/read":
		var p struct {
			URI string `json:"uri"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil || p.URI == "" {
			return rpcErr(req, -32602, "resources/read needs a uri")
		}
		text, err := readResource(api, p.URI)
		if err != nil {
			return rpcErr(req, resourceErrCode(err), err.Error())
		}
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{
			"contents": []map[string]any{{"uri": p.URI, "mimeType": "text/markdown", "text": text}},
		}}
	case "prompts/list":
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"prompts": promptList()}}
	case "prompts/get":
		var p struct {
			Name      string            `json:"name"`
			Arguments map[string]string `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return rpcErr(req, -32602, "invalid prompts/get params")
		}
		result, err := getPrompt(api, p.Name, p.Arguments)
		if err != nil {
			return rpcErr(req, -32602, err.Error())
		}
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: result}
	case "tools/list":
		tools := toolDefinitions()
		if !allowDelete {
			tools = slices.DeleteFunc(tools, func(t map[string]any) bool { return t["name"] == "delete_issue" })
		}
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"tools": tools}}
	case "tools/call":
		var call struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &call); err != nil {
			return rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &rpcError{Code: -32602, Message: "invalid tool call params"},
			}
		}
		if call.Name == "delete_issue" && !allowDelete {
			return rpcErr(req, -32602, "delete_issue is off: start velo mcp with --allow-delete to use it")
		}
		text, err := dispatchTool(api, call.Name, call.Arguments)
		if errors.Is(err, errUnknownTool) {
			// MCP: an unknown tool is a protocol error, not a tool result.
			return rpcErr(req, -32602, err.Error())
		}
		if err != nil {
			return rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result: toolResult{
					Content: []toolContent{{Type: "text", Text: err.Error()}},
					IsError: true,
				},
			}
		}
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: toolResult{
				Content: []toolContent{{Type: "text", Text: text}},
			},
		}
	default:
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: "method not found: " + req.Method},
		}
	}
}

func strArg(args map[string]any, key string) string {
	v, ok := args[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

// checkIntArgs refuses an integer argument that is not a whole number
// ("urgent", "3", 2.5), which intPtrArg would otherwise drop or truncate.
func checkIntArgs(args map[string]any, keys ...string) error {
	for _, k := range keys {
		switch v := args[k].(type) {
		case nil, int:
		case float64:
			if v != math.Trunc(v) {
				return fmt.Errorf("%s must be a whole number, got %v", k, v)
			}
		default:
			return fmt.Errorf("%s must be a whole number, got %v", k, v)
		}
	}
	return nil
}

// checkKnownArgs refuses arguments the tool's input schema does not list, so
// a misspelled name (status for state) is not dropped in silence.
func checkKnownArgs(name string, args map[string]any) error {
	var props map[string]any
	for _, tool := range toolList() {
		if tool["name"] == name {
			props = tool["inputSchema"].(map[string]any)["properties"].(map[string]any)
		}
	}
	var unknown []string
	for key := range args {
		if _, ok := props[key]; !ok {
			unknown = append(unknown, strconv.Quote(key))
		}
	}
	if len(unknown) == 0 {
		return nil
	}
	valid := make([]string, 0, len(props))
	for key := range props {
		valid = append(valid, key)
	}
	slices.Sort(unknown)
	slices.Sort(valid)
	noun := "argument"
	if len(unknown) > 1 {
		noun = "arguments"
	}
	return fmt.Errorf("unknown %s %s for %s; valid arguments: %s",
		noun, strings.Join(unknown, ", "), name, strings.Join(valid, ", "))
}

// checkUpdateIssueTypes refuses update_issue arguments of the wrong JSON type,
// which strArg would turn into text ("42", "map[]") and strSliceArg would drop.
func checkUpdateIssueTypes(args map[string]any) error {
	for _, k := range []string{"title", "description", "state", "parent", "assignee", "cycle", "start_date", "due_date"} {
		if v := args[k]; v != nil {
			if _, ok := v.(string); !ok {
				return fmt.Errorf("%s must be a string, got %v", k, v)
			}
		}
	}
	if v := args["labels"]; v != nil {
		arr, ok := v.([]any)
		if !ok {
			return fmt.Errorf("labels must be an array of names, got %v", v)
		}
		for _, item := range arr {
			if _, ok := item.(string); !ok {
				return fmt.Errorf("labels must be an array of names, got %v", v)
			}
		}
	}
	return nil
}

func intPtrArg(args map[string]any, key string) *int {
	v, ok := args[key]
	if !ok || v == nil {
		return nil
	}
	switch n := v.(type) {
	case float64:
		i := int(n)
		return &i
	case int:
		return &n
	}
	return nil
}

func strSliceArg(args map[string]any, key string) []string {
	v, ok := args[key]
	if !ok || v == nil {
		return nil
	}
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		out = append(out, fmt.Sprint(item))
	}
	return out
}

func toPrettyJSON(v any) string {
	b, _ := json.MarshalIndent(v, "", "  ")
	return string(b)
}

func dispatchTool(api *client.Client, name string, args map[string]any) (string, error) {
	if _, ok := toolHints[name]; !ok {
		return "", fmt.Errorf("%w: %s", errUnknownTool, name)
	}
	if name == "create_issue" || name == "update_issue" {
		if err := checkKnownArgs(name, args); err != nil {
			return "", err
		}
	}
	if err := checkIntArgs(args, "priority", "limit", "index"); err != nil {
		return "", err
	}
	switch name {
	case "list_projects":
		projects, err := api.ListProjects()
		if err != nil {
			return "", err
		}
		return toPrettyJSON(projects), nil

	case "list_issues":
		limit := 30
		if l := intPtrArg(args, "limit"); l != nil && *l > 0 {
			limit = *l
		}
		issues, err := api.ListIssues(client.IssueQuery{
			Project:   strArg(args, "project"),
			State:     strArg(args, "state"),
			Category:  strArg(args, "category"),
			Query:     strArg(args, "query"),
			Assignee:  strArg(args, "assignee"),
			Cycle:     strArg(args, "cycle"),
			Label:     strArg(args, "label"),
			Parent:    strArg(args, "parent"),
			Priority:  intPtrArg(args, "priority"),
			Limit:     limit,
			Unblocked: args["unblocked"] == true,
		})
		if err != nil {
			return "", err
		}
		return toPrettyJSON(issues), nil

	case "get_issue":
		ref := strArg(args, "ref")
		if ref == "" {
			return "", fmt.Errorf("ref is required (e.g. DEV-1)")
		}
		detail, err := api.GetIssueDetail(ref)
		if err != nil {
			return "", err
		}
		return toPrettyJSON(detail), nil

	case "create_issue":
		prio := 0
		if p := intPtrArg(args, "priority"); p != nil {
			prio = *p
		}
		iss, err := api.CreateIssue(db.CreateIssueInput{
			ProjectRef:  strArg(args, "project"),
			ParentRef:   strArg(args, "parent"),
			Title:       strArg(args, "title"),
			Description: strArg(args, "description"),
			StateID:     strArg(args, "state"),
			Priority:    prio,
			AssigneeID:  strArg(args, "assignee"),
			CycleID:     strArg(args, "cycle"),
			StartDate:   strArg(args, "start_date"),
			DueDate:     strArg(args, "due_date"),
			LabelIDs:    strSliceArg(args, "labels"),
		})
		if err != nil {
			return "", err
		}
		return toPrettyJSON(iss), nil

	case "update_issue":
		ref := strArg(args, "ref")
		if ref == "" {
			return "", fmt.Errorf("ref is required (e.g. DEV-1)")
		}
		if err := checkUpdateIssueTypes(args); err != nil {
			return "", err
		}
		// A missing key or null keeps the field, as over HTTP.
		var patch db.UpdateIssueInput
		if args["title"] != nil {
			s := strArg(args, "title")
			patch.Title = &s
		}
		if args["description"] != nil {
			s := strArg(args, "description")
			patch.Description = &s
		}
		if args["state"] != nil {
			s := strArg(args, "state")
			patch.StateID = &s
		}
		if p := intPtrArg(args, "priority"); p != nil {
			patch.Priority = p
		}
		if args["parent"] != nil {
			s := strArg(args, "parent")
			patch.ParentID = &s
		}
		if args["assignee"] != nil {
			s := strArg(args, "assignee")
			patch.AssigneeID = &s
		}
		if args["cycle"] != nil {
			s := strArg(args, "cycle")
			patch.CycleID = &s
		}
		if args["start_date"] != nil {
			s := strArg(args, "start_date")
			patch.StartDate = &s
		}
		if args["due_date"] != nil {
			s := strArg(args, "due_date")
			patch.DueDate = &s
		}
		if args["labels"] != nil {
			lbs := strSliceArg(args, "labels")
			patch.LabelIDs = &lbs
		}
		iss, err := api.UpdateIssue(ref, patch)
		if err != nil {
			return "", err
		}
		return toPrettyJSON(iss), nil

	case "add_comment":
		cm, err := api.AddComment(strArg(args, "ref"), strArg(args, "body"))
		if err != nil {
			return "", err
		}
		return toPrettyJSON(cm), nil

	case "search_issues":
		limit := 20
		if l := intPtrArg(args, "limit"); l != nil && *l > 0 {
			limit = *l
		}
		hits, err := api.SearchIssues(strArg(args, "query"), limit)
		if err != nil {
			return "", err
		}
		return toPrettyJSON(hits), nil

	case "list_notifications":
		unreadOnly := false
		if v, ok := args["unread_only"]; ok && v != nil {
			b, isBool := v.(bool)
			if !isBool {
				return "", fmt.Errorf("unread_only must be a boolean")
			}
			unreadOnly = b
		}
		limit := 0
		if l := intPtrArg(args, "limit"); l != nil && *l > 0 {
			limit = *l
		}
		list, err := api.ListNotifications(unreadOnly, limit)
		if err != nil {
			return "", err
		}
		return toPrettyJSON(list), nil

	case "delete_issue":
		ref := strArg(args, "ref")
		if ref == "" {
			return "", fmt.Errorf("ref is required (e.g. DEV-1)")
		}
		if err := api.DeleteIssue(ref); err != nil {
			return "", err
		}
		return "Deleted " + ref, nil

	case "get_project":
		bundle, err := api.GetProject(strArg(args, "project"))
		if err != nil {
			return "", err
		}
		return toPrettyJSON(bundle), nil

	case "list_users":
		users, err := api.ListUsers()
		if err != nil {
			return "", err
		}
		return toPrettyJSON(users), nil

	case "create_label":
		lb, err := api.CreateLabel(strArg(args, "project"), strArg(args, "name"), strArg(args, "color"))
		if err != nil {
			return "", err
		}
		return toPrettyJSON(lb), nil

	case "create_cycle":
		cy, err := api.CreateCycle(strArg(args, "project"), strArg(args, "name"),
			strArg(args, "start_date"), strArg(args, "end_date"), strArg(args, "status"))
		if err != nil {
			return "", err
		}
		return toPrettyJSON(cy), nil

	case "update_cycle":
		cy, err := api.FindCycle(strArg(args, "project"), strArg(args, "cycle"))
		if err != nil {
			return "", err
		}
		var patch db.UpdateCycleInput
		for key, field := range map[string]**string{
			"name": &patch.Name, "description": &patch.Description,
			"start_date": &patch.StartDate, "end_date": &patch.EndDate, "status": &patch.Status,
		} {
			if v, ok := args[key]; ok && v != nil { // null means "keep", as over HTTP
				s := strArg(args, key)
				*field = &s
			}
		}
		if patch == (db.UpdateCycleInput{}) {
			return "", fmt.Errorf("nothing to change: pass name, description, start_date, end_date or status")
		}
		updated, err := api.UpdateCycle(cy.ID, patch)
		if err != nil {
			return "", err
		}
		return toPrettyJSON(updated), nil

	case "next_issue":
		iss, err := api.NextIssue(strArg(args, "project"), strArg(args, "label"))
		if err != nil {
			return "", err
		}
		if iss == nil {
			return "No issue is waiting: nothing unstarted, unassigned and unblocked matches.", nil
		}
		return toPrettyJSON(iss), nil

	case "claim_issue":
		iss, err := api.ClaimIssue(strArg(args, "ref"))
		if err != nil {
			return "", err
		}
		return toPrettyJSON(iss), nil

	case "check_item":
		index := 0
		if i := intPtrArg(args, "index"); i != nil {
			index = *i
		}
		checked := true
		if v, ok := args["checked"].(bool); ok {
			checked = v
		}
		iss, err := api.CheckItem(strArg(args, "ref"), strArg(args, "item"), index, strArg(args, "expect"), checked)
		if err != nil {
			return "", err
		}
		return iss.Description, nil

	case "link_issues":
		iss, err := api.LinkIssues(strArg(args, "ref"), strArg(args, "kind"), strArg(args, "target"))
		if err != nil {
			return "", err
		}
		return toPrettyJSON(iss.Links), nil

	case "unlink_issues":
		iss, err := api.UnlinkIssues(strArg(args, "ref"), strArg(args, "target"))
		if err != nil {
			return "", err
		}
		return toPrettyJSON(iss.Links), nil

	case "export_project":
		format := strArg(args, "format")
		if format == "" {
			format = "markdown"
		}
		out, err := api.ExportProject(strArg(args, "project"), format)
		if err != nil {
			return "", err
		}
		return string(out), nil

	default:
		return "", fmt.Errorf("%w: %s", errUnknownTool, name)
	}
}

var errUnknownTool = errors.New("unknown tool")

// latestProtocolVersion is the newest MCP version Velo speaks. It also
// speaks 2024-11-05, but not 2025-03-26, which requires JSON-RPC batching.
const latestProtocolVersion = "2025-06-18"

// negotiateVersion answers the client's version when Velo supports it, and
// otherwise another one Velo supports, as the MCP lifecycle requires: a
// client asking for 2025-03-26 may know no later version, so it gets
// 2024-11-05; any other gets the latest.
func negotiateVersion(asked string) string {
	switch asked {
	case "2024-11-05", latestProtocolVersion:
		return asked
	case "2025-03-26":
		return "2024-11-05"
	}
	return latestProtocolVersion
}

// toolHints are each tool's MCP annotations: [readOnly, destructive,
// idempotent]. No tool reaches outside Velo, so openWorldHint is false.
var toolHints = map[string][3]bool{
	"list_projects":      {true, false, true},
	"get_project":        {true, false, true},
	"list_users":         {true, false, true},
	"list_issues":        {true, false, true},
	"get_issue":          {true, false, true},
	"search_issues":      {true, false, true},
	"next_issue":         {true, false, true},
	"export_project":     {true, false, true},
	"list_notifications": {true, false, true},
	"create_issue":       {false, false, false},
	"add_comment":        {false, false, false},
	"create_label":       {false, false, false},
	"create_cycle":       {false, false, false},
	"update_issue":       {false, true, true}, // overwrites fields
	"update_cycle":       {false, true, true},
	"check_item":         {false, false, true},
	"link_issues":        {false, false, true},
	"claim_issue":        {false, false, true},
	"delete_issue":       {false, true, true},
	"unlink_issues":      {false, true, true},
}

func toolDefinitions() []map[string]any {
	tools := toolList()
	for _, tool := range tools {
		h := toolHints[tool["name"].(string)]
		tool["annotations"] = map[string]any{
			"readOnlyHint":    h[0],
			"destructiveHint": h[1],
			"idempotentHint":  h[2],
			"openWorldHint":   false,
		}
	}
	return tools
}

func toolList() []map[string]any {
	return []map[string]any{
		{
			"name":        "list_projects",
			"description": "List all Velo projects with keys and open issue counts.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			"name":        "list_issues",
			"description": "List issues filtered by project key (e.g. DEV), workflow state name, category (backlog|unstarted|started|completed|canceled), priority (0..4), or search query.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"project":   map[string]any{"type": "string", "description": "Project key such as DEV"},
					"state":     map[string]any{"type": "string", "description": "Workflow state name such as Todo or In Progress"},
					"category":  map[string]any{"type": "string", "description": "backlog, unstarted, started, completed, or canceled"},
					"priority":  map[string]any{"type": "integer", "description": "0=None, 1=Low, 2=Medium, 3=High, 4=Urgent"},
					"query":     map[string]any{"type": "string", "description": "Optional query: assignee:me|none|<email> state:\"In Progress\" label:bug (repeat for all of several) priority:3|>=high (0-4 or none, low, medium, high, urgent; =, >, >=, <, <=) cycle:\"Sprint 1\"|none project:DEV parent:DEV-1 is:open|closed|blocked|unblocked|overdue has:parent|due no:parent|due; other words are full-text search. Quote values with spaces, and text containing a colon. An unknown key is an error."},
					"assignee":  map[string]any{"type": "string", "description": "User email, \"me\", or \"none\" for unassigned"},
					"cycle":     map[string]any{"type": "string", "description": "Cycle name, or \"none\" for issues without a cycle"},
					"label":     map[string]any{"type": "string", "description": "Label name"},
					"parent":    map[string]any{"type": "string", "description": "Parent identifier (e.g. DEV-1) to list its sub-issues, or \"root\" for top-level only"},
					"unblocked": map[string]any{"type": "boolean", "description": "Only issues not blocked by an unfinished issue"},
					"limit":     map[string]any{"type": "integer", "description": "Max issues to return (default 30)"},
				},
			},
		},
		{
			"name":        "get_issue",
			"description": "Get full details, sub-issues, comments, and activity log for an issue identifier (e.g. DEV-12).",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"ref": map[string]any{"type": "string", "description": "Issue identifier (e.g. DEV-12) or ID"},
				},
				"required": []string{"ref"},
			},
		},
		{
			"name":        "create_issue",
			"description": "Create a new issue or sub-issue in a project.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"project":     map[string]any{"type": "string", "description": "Project key (e.g. DEV)"},
					"title":       map[string]any{"type": "string", "description": "Concise issue title"},
					"description": map[string]any{"type": "string", "description": "Markdown description / acceptance criteria"},
					"state":       map[string]any{"type": "string", "description": "Optional initial state name (default Todo)"},
					"priority":    map[string]any{"type": "integer", "description": "0=None, 1=Low, 2=Medium, 3=High, 4=Urgent"},
					"parent":      map[string]any{"type": "string", "description": "Optional parent issue identifier (e.g. DEV-1) to create a sub-issue"},
					"assignee":    map[string]any{"type": "string", "description": "Optional assignee email, or \"me\""},
					"cycle":       map[string]any{"type": "string", "description": "Optional cycle name"},
					"start_date":  map[string]any{"type": "string", "description": "Optional start date, YYYY-MM-DD, no later than due_date (shown on the Timeline)"},
					"due_date":    map[string]any{"type": "string", "description": "Optional due date, YYYY-MM-DD"},
					"labels":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Label names such as bug, feature; they must already exist in the project (create_label), otherwise the call fails"},
				},
				"required":             []string{"project", "title"},
				"additionalProperties": false,
			},
		},
		{
			"name":        "update_issue",
			"description": "Update an existing issue's workflow state (e.g. 'In Progress', 'In Review', 'Done'), priority, title, description, assignee, cycle, start or due date, parent, or labels. Omit a field or pass null to keep it; pass an empty string to clear assignee, cycle, start date, due date or parent.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"ref":         map[string]any{"type": "string", "description": "Issue identifier (e.g. DEV-12)"},
					"state":       map[string]any{"type": "string", "description": "Target state name (e.g. In Progress, In Review, Done)"},
					"priority":    map[string]any{"type": "integer", "description": "0..4"},
					"title":       map[string]any{"type": "string"},
					"description": map[string]any{"type": "string"},
					"parent":      map[string]any{"type": "string", "description": "Parent identifier (e.g. DEV-1)"},
					"assignee":    map[string]any{"type": "string", "description": "User email or \"me\""},
					"cycle":       map[string]any{"type": "string", "description": "Cycle name"},
					"start_date":  map[string]any{"type": "string", "description": "Start date YYYY-MM-DD, no later than the due date"},
					"due_date":    map[string]any{"type": "string", "description": "Due date YYYY-MM-DD"},
					"labels":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Full list of label names (replaces current labels); each must already exist in the project"},
				},
				"required":             []string{"ref"},
				"additionalProperties": false,
			},
		},
		{
			"name":        "add_comment",
			"description": "Add a Markdown comment to an issue (e.g. implementation summary, root cause, commit hash).",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"ref":  map[string]any{"type": "string", "description": "Issue identifier (e.g. DEV-12)"},
					"body": map[string]any{"type": "string", "description": "Markdown comment body"},
				},
				"required": []string{"ref", "body"},
			},
		},
		{
			"name":        "search_issues",
			"description": "Search issues across projects: full text over identifiers, titles and descriptions (Vietnamese accents fold), plus filters in the same query syntax as list_issues, e.g. \"assignee:me is:open login\".",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query": map[string]any{"type": "string", "description": "Keywords, an identifier, and/or filters: assignee:me|none|<email> state:\"In Progress\" label:bug (repeat for all of several) priority:3|>=high (0-4 or none, low, medium, high, urgent; =, >, >=, <, <=) cycle:\"Sprint 1\"|none project:DEV parent:DEV-1 is:open|closed|blocked|unblocked|overdue has:parent|due no:parent|due; other words are full-text search. Quote values with spaces, and text containing a colon. An unknown key is an error."},
					"limit": map[string]any{"type": "integer", "description": "Max results (default 20)"},
				},
				"required": []string{"query"},
			},
		},
		{
			"name":        "list_notifications",
			"description": "List your notifications, newest first, with the unread count: someone else commented on, changed the state of (kind \"state\"), or changed the assignee of (kind \"assigned\") an issue you watch or are assigned to. You watch issues you created, are assigned to or commented on. Listing does not mark them read.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"unread_only": map[string]any{"type": "boolean", "description": "Only unread notifications"},
					"limit":       map[string]any{"type": "integer", "description": "Max results (default 50, at most 200)"},
				},
			},
		},
		{
			"name":        "delete_issue",
			"description": "Permanently delete an issue with its comments and activity. Sub-issues are kept and become top-level.",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{"ref": map[string]any{"type": "string", "description": "Issue identifier (e.g. DEV-12)"}},
				"required":   []string{"ref"},
			},
		},
		{
			"name":        "get_project",
			"description": "Get a project with its workflow states, labels and cycles (names usable in other tools).",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{"project": map[string]any{"type": "string", "description": "Project key (e.g. DEV)"}},
				"required":   []string{"project"},
			},
		},
		{
			"name":        "list_users",
			"description": "List workspace users (emails usable as assignee).",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			"name":        "create_label",
			"description": "Create a label in a project.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"project": map[string]any{"type": "string", "description": "Project key (e.g. DEV)"},
					"name":    map[string]any{"type": "string"},
					"color":   map[string]any{"type": "string", "description": "Optional hex color such as #ef4444"},
				},
				"required": []string{"project", "name"},
			},
		},
		{
			"name":        "create_cycle",
			"description": "Create a cycle (sprint) in a project. Names are unique in a project ignoring case; a taken name is refused.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"project":    map[string]any{"type": "string", "description": "Project key (e.g. DEV)"},
					"name":       map[string]any{"type": "string"},
					"start_date": map[string]any{"type": "string", "description": "YYYY-MM-DD"},
					"end_date":   map[string]any{"type": "string", "description": "YYYY-MM-DD"},
					"status":     map[string]any{"type": "string", "description": "active (default), upcoming, or completed"},
				},
				"required": []string{"project", "name"},
			},
		},
		{
			"name":        "update_cycle",
			"description": "Change a cycle (sprint), e.g. mark it active or completed. Only the fields you pass change; omit a field (or send null) to keep its value. Pass an empty string to clear the description or a date. A new name must not be another cycle's, ignoring case.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"project":     map[string]any{"type": "string", "description": "Project key (e.g. DEV)"},
					"cycle":       map[string]any{"type": "string", "description": "Cycle name (any case) or ID"},
					"name":        map[string]any{"type": "string", "description": "New name"},
					"description": map[string]any{"type": "string", "description": "New description; empty clears it"},
					"start_date":  map[string]any{"type": "string", "description": "YYYY-MM-DD"},
					"end_date":    map[string]any{"type": "string", "description": "YYYY-MM-DD"},
					"status":      map[string]any{"type": "string", "description": "upcoming, active or completed"},
				},
				"required": []string{"project", "cycle"},
			},
		},
		{
			"name":        "next_issue",
			"description": "Get the next issue to work on: unstarted, unassigned and not blocked, most urgent first. Call claim_issue on it before starting.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"project": map[string]any{"type": "string", "description": "Optional project key (e.g. DEV)"},
					"label":   map[string]any{"type": "string", "description": "Optional label name, e.g. agent"},
				},
			},
		},
		{
			"name":        "claim_issue",
			"description": "Assign an issue to yourself and move it to In Progress. Fails if someone else holds it, it is finished, or it is blocked, so two agents never take the same work.",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{"ref": map[string]any{"type": "string", "description": "Issue identifier (e.g. DEV-12)"}},
				"required":   []string{"ref"},
			},
		},
		{
			"name":        "check_item",
			"description": "Tick (or untick) one '- [ ]' item in an issue's description, e.g. an acceptance criterion you finished. Choose it by text (exact match, or a unique part) or by 1-based index. Returns the updated description.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"ref":     map[string]any{"type": "string", "description": "Issue identifier (e.g. DEV-12)"},
					"item":    map[string]any{"type": "string", "description": "Item text or a unique part of it"},
					"index":   map[string]any{"type": "integer", "description": "1-based position among the checklist items (instead of item)"},
					"expect":  map[string]any{"type": "string", "description": "With index: the text that item must still have (ignoring case); if the description changed, nothing is ticked and the error says what is there now"},
					"checked": map[string]any{"type": "boolean", "description": "false to untick; default true"},
				},
				"required": []string{"ref"},
			},
		},
		{
			"name":        "link_issues",
			"description": "Link two issues in the same project, e.g. DEV-1 blocks DEV-2. Blocked issues show blocked_by_count > 0 until their blockers are done. A blocks link that would close a loop is refused with a conflict naming the existing chain.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"ref":    map[string]any{"type": "string", "description": "Issue identifier (e.g. DEV-1)"},
					"kind":   map[string]any{"type": "string", "description": "blocks, blocked_by, relates, duplicates or duplicated_by"},
					"target": map[string]any{"type": "string", "description": "Other issue identifier (e.g. DEV-2)"},
				},
				"required": []string{"ref", "kind", "target"},
			},
		},
		{
			"name":        "unlink_issues",
			"description": "Remove every link between two issues.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"ref":    map[string]any{"type": "string", "description": "Issue identifier (e.g. DEV-1)"},
					"target": map[string]any{"type": "string", "description": "Other issue identifier (e.g. DEV-2)"},
				},
				"required": []string{"ref", "target"},
			},
		},
		{
			"name":        "export_project",
			"description": "Export a whole project as Markdown (readable summary) or JSON (full bundle).",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"project": map[string]any{"type": "string", "description": "Project key (e.g. DEV)"},
					"format":  map[string]any{"type": "string", "description": "markdown (default) or json"},
				},
				"required": []string{"project"},
			},
		},
	}
}

// validID reports whether id is absent, null, a string or a number, the
// only id types JSON-RPC 2.0 allows.
func validID(id json.RawMessage) bool {
	if len(id) == 0 {
		return true
	}
	switch c := id[0]; {
	case c == 'n', c == '"', c == '-', c >= '0' && c <= '9':
		return true
	}
	return false
}

// resourceErrCode is -32002 (MCP: resource not found) for an unknown URI or
// a 404, and -32603 (internal error) for any other failure.
func resourceErrCode(err error) int {
	var apiErr *client.APIError
	if errors.Is(err, errUnknownResource) || (errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound) {
		return -32002
	}
	return -32603
}

func rpcErr(req rpcRequest, code int, msg string) rpcResponse {
	return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: code, Message: msg}}
}
