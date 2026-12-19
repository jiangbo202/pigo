package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/jiangbo202/pigo/internal/model"
)

type Permission string

const (
	Read      Permission = "read"
	Write     Permission = "write"
	Overwrite Permission = "overwrite"
	Shell     Permission = "bash"
)

type Policy struct {
	Write     bool
	Overwrite bool
	Shell     bool
	Isolation *ShellIsolation
}

func (p Policy) allows(permission Permission) bool {
	switch permission {
	case Read:
		return true
	case Write:
		return p.Write
	case Overwrite:
		return p.Overwrite
	case Shell:
		return p.Shell
	default:
		return false
	}
}

type parameter struct {
	name        string
	description string
	kind        string
	required    bool
	max         int
}

type entry struct {
	definition model.Tool
	parameters []parameter
	permission Permission
	prepare    func(context.Context, arguments) (Action, error)
}

// Field describes the supported subset of an extension tool's JSON schema.
type Field struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Type        string `json:"type"`
	Required    bool   `json:"required"`
	Max         int    `json:"max,omitempty"`
}

type ExtensionTool struct {
	Name        string                                               `json:"name"`
	Description string                                               `json:"description"`
	Permission  Permission                                           `json:"permission"`
	Fields      []Field                                              `json:"fields"`
	Run         func(context.Context, json.RawMessage) model.Outcome `json:"-"`
}

// AddTools registers all tools together, leaving the registry intact on error.
func (r *Registry) AddTools(items []ExtensionTool) error {
	staged := *r
	staged.entries = append([]entry(nil), r.entries...)
	for _, item := range items {
		if err := staged.Add(item); err != nil {
			return err
		}
	}
	r.entries = staged.entries
	return nil
}

func (r *Registry) Add(tool ExtensionTool) error {
	if !validToolName.MatchString(tool.Name) || strings.TrimSpace(tool.Description) == "" || len(tool.Description) > 2048 || tool.Run == nil {
		return errors.New("invalid extension tool")
	}
	switch tool.Permission {
	case Read, Write, Shell:
	default:
		return errors.New("invalid extension tool permission")
	}
	for _, item := range r.entries {
		if item.definition.Name == tool.Name {
			return fmt.Errorf("duplicate tool %q", tool.Name)
		}
	}
	var params []parameter
	seen := map[string]bool{}
	for _, field := range tool.Fields {
		if !validToolName.MatchString(field.Name) || seen[field.Name] || field.Max < 0 || field.Max > 1<<20 {
			return errors.New("invalid extension tool field")
		}
		switch field.Type {
		case "string", "boolean":
		case "integer":
			if field.Max == 0 {
				return errors.New("extension integer field requires max")
			}
		default:
			return errors.New("unsupported extension field type")
		}
		seen[field.Name] = true
		params = append(params, parameter{field.Name, field.Description, field.Type, field.Required, field.Max})
	}
	r.register(tool.Name, tool.Description, tool.Permission, func(_ context.Context, args arguments) (Action, error) {
		payload, err := json.Marshal(args)
		if err != nil {
			return Action{}, err
		}
		var preview, detail string
		if tool.Permission != Read {
			preview = fmt.Sprintf("extension tool %s (permission %s)\n%s", tool.Name, tool.Permission, payload)
		} else {
			detail = string(payload)
		}
		return Action{Preview: preview, Detail: detail, Apply: func(ctx context.Context) model.Outcome { return tool.Run(ctx, payload) }}, nil
	}, params...)
	return nil
}

var validToolName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

type Action struct {
	Preview string
	Detail  string // Display-only text for calls that do not require approval.
	Apply   func(context.Context) model.Outcome
	Change  *FileChange
}

type Registry struct {
	root                 *os.Root
	policy               Policy
	entries              []entry
	bashApprovalPatterns []*regexp.Regexp
}

func (r *Registry) AddBashApprovalPatterns(patterns []*regexp.Regexp) {
	r.bashApprovalPatterns = append(r.bashApprovalPatterns, patterns...)
}

func (r *Registry) BashApprovalRequired(arguments json.RawMessage) bool {
	if len(r.bashApprovalPatterns) == 0 {
		return false
	}
	var args struct{ Command string }
	_ = json.Unmarshal(arguments, &args) // The built-in tool has already validated the arguments.
	for _, pattern := range r.bashApprovalPatterns {
		if pattern.MatchString(args.Command) {
			return true
		}
	}
	return false
}

const (
	maxFileBytes    = 1 << 20
	maxReadBytes    = 16 << 10
	maxShellBytes   = 32 << 10
	maxShellSeconds = 60
)

func Open(workspace string, policy Policy) (*Registry, error) {
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, err
	}
	r := &Registry{root: root, policy: policy}
	path := parameter{"path", "Workspace-relative file path", "string", true, 4096}
	r.register("read", "Read a UTF-8 project file or a supported image. Text lines are 1-based and end_line is inclusive.", Read, r.prepareRead,
		path, parameter{"start_line", "First line", "integer", false, maxFileBytes},
		parameter{"end_line", "Last line", "integer", false, maxFileBytes})
	r.register("edit", "Replace one unique, exact text match in an existing UTF-8 file.", Write, r.prepareEdit,
		path, parameter{"old_text", "Existing text to match once", "string", true, 0},
		parameter{"new_text", "Replacement text", "string", true, 0})
	r.register("write", "Create a UTF-8 file, or replace an existing one when overwrite is explicitly authorized.", Write, r.prepareWrite,
		path, parameter{"content", "Complete file content", "string", true, 0},
		parameter{"overwrite", "Explicitly request replacement of an existing file", "boolean", false, 0})
	r.register("bash", "Run a shell command in the project and report combined stdout and stderr and the exit status. PIGO_PROVIDER, PIGO_MODEL, PIGO_REASONING_LEVEL, PIGO_SESSION_ID and PIGO_SESSION_FILE describe the active session when available.", Shell, r.prepareBash,
		parameter{"command", "Complete Bash command", "string", true, 8192},
		parameter{"cwd", "Workspace-relative directory, defaults to the workspace root", "string", false, 4096},
		parameter{"timeout_seconds", "Maximum runtime in seconds, defaults to 30", "integer", false, maxShellSeconds},
		parameter{"output_limit", "Maximum output bytes, defaults to 16 KiB", "integer", false, maxShellBytes})
	return r, nil
}

func (r *Registry) Close() error { return r.root.Close() }

func (r *Registry) register(name, description string, permission Permission, prepare func(context.Context, arguments) (Action, error), params ...parameter) {
	properties := make(map[string]map[string]any, len(params))
	required := []string{}
	for _, p := range params {
		property := map[string]any{"type": p.kind, "description": p.description}
		if p.kind == "integer" {
			property["minimum"], property["maximum"] = 1, p.max
		}
		if p.kind == "string" && p.max > 0 {
			property["maxLength"] = p.max
		}
		properties[p.name] = property
		if p.required {
			required = append(required, p.name)
		}
	}
	schema, err := json.Marshal(map[string]any{
		"type": "object", "properties": properties, "required": required, "additionalProperties": false,
	})
	if err != nil {
		panic(err)
	}
	r.entries = append(r.entries, entry{model.Tool{Name: name, Description: description, Parameters: schema}, params, permission, prepare})
}

func (r *Registry) Definitions() []model.Tool {
	var list []model.Tool
	for _, item := range r.entries {
		if r.policy.allows(item.permission) {
			list = append(list, item.definition)
		}
	}
	return list
}

func (r *Registry) Prepare(ctx context.Context, call model.ToolCall) (Action, model.Outcome) {
	for _, item := range r.entries {
		if call.Name != item.definition.Name {
			continue
		}
		args, err := parseArguments(call.Arguments, item.parameters)
		if err != nil {
			return Action{}, outcome(model.ToolInvalid, err.Error())
		}
		if !r.policy.allows(item.permission) || (call.Name == "write" && args.boolean("overwrite") && !r.policy.allows(Overwrite)) {
			return Action{}, outcome(model.ToolDenied, "tool operation requires explicit authorization")
		}
		action, err := item.prepare(ctx, args)
		if err != nil {
			return Action{}, outcome(model.ToolFailed, err.Error())
		}
		return action, model.Outcome{}
	}
	return Action{}, outcome(model.ToolInvalid, "unknown tool")
}

type arguments map[string]any

func (a arguments) text(name string) string {
	value, _ := a[name].(string)
	return value
}

func (a arguments) integer(name string, fallback int) int {
	if value, ok := a[name].(int); ok {
		return value
	}
	return fallback
}

func (a arguments) boolean(name string) bool {
	value, _ := a[name].(bool)
	return value
}

func parseArguments(data []byte, fields []parameter) (arguments, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil, errors.New("tool arguments must be a JSON object")
	}
	values := make(arguments, len(fields))
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, errors.New("invalid tool arguments")
		}
		name, ok := token.(string)
		if !ok {
			return nil, errors.New("invalid argument name")
		}
		var spec *parameter
		for i := range fields {
			if fields[i].name == name {
				spec = &fields[i]
				break
			}
		}
		if spec == nil {
			return nil, fmt.Errorf("unknown argument %q", name)
		}
		if _, exists := values[name]; exists {
			return nil, fmt.Errorf("duplicate argument %q", name)
		}
		var raw json.RawMessage
		if err := decoder.Decode(&raw); err != nil {
			return nil, errors.New("invalid tool arguments")
		}
		if bytes.Equal(raw, []byte("null")) {
			return nil, fmt.Errorf("argument %q cannot be null", name)
		}
		value, err := spec.decode(raw)
		if err != nil {
			return nil, err
		}
		values[name] = value
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim('}') {
		return nil, errors.New("invalid tool arguments")
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errors.New("unexpected data after tool arguments")
	}
	for _, field := range fields {
		if _, exists := values[field.name]; field.required && !exists {
			return nil, fmt.Errorf("missing argument %q", field.name)
		}
	}
	return values, nil
}

func (p parameter) decode(raw json.RawMessage) (any, error) {
	switch p.kind {
	case "string":
		var value string
		if json.Unmarshal(raw, &value) == nil && (p.max == 0 || utf8.RuneCountInString(value) <= p.max) && !strings.ContainsRune(value, 0) {
			return value, nil
		}
	case "integer":
		var value int
		if json.Unmarshal(raw, &value) == nil && value >= 1 && value <= p.max {
			return value, nil
		}
	case "boolean":
		var value bool
		if json.Unmarshal(raw, &value) == nil {
			return value, nil
		}
	}
	return nil, fmt.Errorf("invalid %s argument %q", p.kind, p.name)
}

func outcome(status model.ToolStatus, output string) model.Outcome {
	return model.Outcome{Status: status, Output: output}
}
