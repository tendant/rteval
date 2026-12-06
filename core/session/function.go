package session

import (
	"sort"
	"strings"
)

// A scenario tool as a function definition, for adapters and backends
// that offer tools to a model (Zoom's think.tools, the runner's backend
// for GPT-Live delegation). Scenarios declare example arguments, not a
// schema, so the schema is inferred from them.

// FunctionName makes a tool name a valid function identifier (letters,
// digits, _ and -; "calendar.create" is refused): other characters
// become _. Calls must be mapped back to the scenario's name.
func FunctionName(name string) string {
	return strings.Map(func(r rune) rune {
		if r == '_' || r == '-' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '_'
	}, name)
}

// FunctionDescription is the tool's description, or a generic one.
func FunctionDescription(t ToolDecl) string {
	if t.Description != "" {
		return t.Description
	}
	return "Tool " + t.Name + " offered by the test scenario."
}

// FunctionParameters is a JSON schema for the tool's arguments: each
// example's type, the example itself as a hint (and what the in-repo
// imitations call the tool with), and the scenario's description of it.
// Every argument is required.
func FunctionParameters(t ToolDecl) map[string]any {
	props := map[string]any{}
	names := make([]string, 0, len(t.Arguments))
	for k, v := range t.Arguments {
		typ := "string"
		switch v.(type) {
		case float64, float32, int, int64:
			typ = "number"
		case bool:
			typ = "boolean"
		}
		p := map[string]any{"type": typ, "examples": []any{v}}
		if d := t.Descriptions[k]; d != "" {
			p["description"] = d
		}
		props[k] = p
		names = append(names, k)
	}
	sort.Strings(names)
	return map[string]any{"type": "object", "properties": props, "required": names}
}
