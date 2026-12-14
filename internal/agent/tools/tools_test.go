package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

type testTool struct {
	BaseTool
	run func(context.Context, json.RawMessage) (*ToolResult, error)
}

func (t testTool) Execute(ctx context.Context, args json.RawMessage) (*ToolResult, error) {
	return t.run(ctx, args)
}

func TestRepairJSONDetail(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		want      string
		truncated bool
	}{
		{name: "invalid escape", input: `{"query":"C:\d+"}`, want: `{"query":"C:\\d+"}`},
		{name: "trailing content", input: `{"query":"ok"}{"extra":1}`, want: `{"query":"ok"}`},
		{name: "trailing comma", input: `{"query":"ok",}`, want: `{"query":"ok"}`},
		{name: "single quotes", input: `{'query':'ok'}`, want: `{"query":"ok"}`},
		{name: "truncated", input: `{"query":"ok"`, want: `{"query":"ok"}`, truncated: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, truncated := RepairJSONDetail(test.input)
			if got != test.want || truncated != test.truncated {
				t.Fatalf("got %q, %v, want %q, %v", got, truncated, test.want, test.truncated)
			}
			var value any
			if err := json.Unmarshal([]byte(got), &value); err != nil {
				t.Fatalf("repaired JSON is invalid: %v", err)
			}
		})
	}
}

func TestCastAndValidateParams(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{"count":{"type":"integer"},"enabled":{"type":"boolean"},"tags":{"type":"array"},"name":{"type":"string","minLength":2}},"required":["count","enabled"]}`)
	args := CastParams(json.RawMessage(`{"count":"10","enabled":"yes","tags":"one","name":"甲"}`), schema)
	var fields map[string]any
	if err := json.Unmarshal(args, &fields); err != nil {
		t.Fatal(err)
	}
	if fields["count"] != float64(10) || fields["enabled"] != true {
		t.Fatalf("unexpected cast result: %s", args)
	}
	errors := ValidateParams(args, schema)
	if len(errors) != 1 || errors[0].Param != "name" {
		t.Fatalf("unexpected validation result: %+v", errors)
	}
}

func TestToolRegistryPanicAndTruncate(t *testing.T) {
	registry := NewToolRegistry()
	registry.SetMaxToolOutputSize(240)
	schema := json.RawMessage(`{"type":"object","properties":{"value":{"type":"string"}},"required":["value"]}`)
	registry.RegisterTool(testTool{
		BaseTool: NewBaseTool("panic", "panic", schema),
		run: func(context.Context, json.RawMessage) (*ToolResult, error) {
			panic("unexpected")
		},
	})
	result, err := registry.ExecuteTool(context.Background(), "panic", json.RawMessage(`{"value":"ok"}`))
	if err == nil || result == nil || result.Success || !strings.Contains(result.Error, "internal error") {
		t.Fatalf("panic should be converted to an error: %+v, %v", result, err)
	}
	registry.RegisterTool(testTool{
		BaseTool: NewBaseTool("long", "long", json.RawMessage(`{"type":"object"}`)),
		run: func(context.Context, json.RawMessage) (*ToolResult, error) {
			return &ToolResult{Success: true, Output: strings.Repeat("界", 300)}, nil
		},
	})
	result, err = registry.ExecuteTool(context.Background(), "long", json.RawMessage(`{}`))
	if err != nil || result == nil || utf8.RuneCountInString(result.Output) > 240 || !strings.Contains(result.Output, "truncated") {
		t.Fatalf("long output was not truncated: %v %+v", err, result)
	}
}

func TestToolRegistryFirstRegistrationAndCanonicalArgs(t *testing.T) {
	registry := NewToolRegistry()
	schema := json.RawMessage(`{"type":"object"}`)
	registry.RegisterTool(testTool{BaseTool: NewBaseTool("same", "first", schema), run: func(context.Context, json.RawMessage) (*ToolResult, error) {
		return &ToolResult{Success: true, Output: "first"}, nil
	}})
	registry.RegisterTool(testTool{BaseTool: NewBaseTool("same", "second", schema), run: func(context.Context, json.RawMessage) (*ToolResult, error) {
		return &ToolResult{Success: true, Output: "second"}, nil
	}})
	definitions := registry.GetFunctionDefinitions()
	if len(definitions) != 1 || definitions[0].Description != "first" {
		t.Fatalf("duplicate registration replaced the first tool: %+v", definitions)
	}
	if CanonicalArgs(json.RawMessage(`{"b":2,"a":1}`)) != CanonicalArgs(json.RawMessage(`{"a":1,"b":2}`)) {
		t.Fatal("canonical arguments differ for equivalent objects")
	}
}

func TestToolRegistryPreservesExecutionError(t *testing.T) {
	registry := NewToolRegistry()
	registry.RegisterTool(testTool{
		BaseTool: NewBaseTool("fail", "fail", json.RawMessage(`{"type":"object"}`)),
		run: func(context.Context, json.RawMessage) (*ToolResult, error) {
			return nil, errors.New("SQL logic error: no such table: data")
		},
	})
	result, err := registry.ExecuteTool(context.Background(), "fail", json.RawMessage(`{}`))
	if err == nil || result == nil || result.Success || !strings.Contains(result.Error, "no such table") {
		t.Fatalf("expected original error in ToolResult, got result=%+v err=%v", result, err)
	}
}

func TestValidateReadQueryTrailingSemicolon(t *testing.T) {
	if err := validateReadQuery("SELECT region, SUM(revenue) FROM dataset GROUP BY region;"); err != nil {
		t.Fatalf("trailing semicolon should be allowed: %v", err)
	}
	if err := validateReadQuery("SELECT 1; SELECT 2"); err == nil {
		t.Fatal("multi-statement query should be rejected")
	}
}
