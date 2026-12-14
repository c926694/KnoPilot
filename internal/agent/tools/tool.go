// Package tools 定义 Agent 工具协议、参数处理和工具注册表。
package tools

import (
	"context"
	"encoding/json"
)

// Tool 是 Agent 可以调用的业务工具。
type Tool interface {
	Name() string
	Description() string
	Parameters() json.RawMessage
	Execute(ctx context.Context, args json.RawMessage) (*ToolResult, error)
}

// ConcurrentTool 声明工具是否可以和同一轮的其他只读工具并行执行。
type ConcurrentTool interface {
	ConcurrentSafe() bool
}

// ApprovalTool 声明工具执行前是否需要人工审批。
type ApprovalTool interface {
	RequiresApproval() bool
}

// ToolResult 是工具返回给 Agent 的文本和结构化数据。
type ToolResult struct {
	Success bool                   `json:"success"`
	Output  string                 `json:"output"`
	Data    map[string]interface{} `json:"data,omitempty"`
	Error   string                 `json:"error,omitempty"`
}

// BaseTool 保存工具的名称、描述和 JSON Schema。
type BaseTool struct {
	NameValue        string
	DescriptionValue string
	Schema           json.RawMessage
	Concurrent       bool
	Approval         bool
}

// NewBaseTool 创建带有默认并发属性的工具基础实现。
func NewBaseTool(name, description string, schema json.RawMessage) BaseTool {
	return BaseTool{NameValue: name, DescriptionValue: description, Schema: schema, Concurrent: true}
}

// Name 返回工具名称。
func (t BaseTool) Name() string { return t.NameValue }

// Description 返回工具描述。
func (t BaseTool) Description() string { return t.DescriptionValue }

// Parameters 返回工具参数 JSON Schema。
func (t BaseTool) Parameters() json.RawMessage { return t.Schema }

// ConcurrentSafe 返回工具是否允许并行执行。
func (t BaseTool) ConcurrentSafe() bool { return t.Concurrent }

// RequiresApproval 返回工具是否需要人工审批。
func (t BaseTool) RequiresApproval() bool { return t.Approval }

// ToolDefinition 是发送给模型的稳定工具定义。
type ToolDefinition struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}
