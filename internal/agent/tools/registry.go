package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"
)

// ToolRegistry 管理工具定义与受控执行。
type ToolRegistry struct {
	mu       sync.RWMutex
	tools    map[string]Tool
	maxRunes int
}

var errTruncatedArgs = errors.New("tool arguments were truncated")

// NewToolRegistry 创建空工具注册表。
func NewToolRegistry() *ToolRegistry {
	return &ToolRegistry{tools: make(map[string]Tool)}
}

// SetMaxToolOutputSize 设置工具输出 rune 上限。
func (r *ToolRegistry) SetMaxToolOutputSize(maxRunes int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.maxRunes = maxRunes
}

// RegisterTool 注册工具。重复名称保留首次注册的工具。
func (r *ToolRegistry) RegisterTool(tool Tool) {
	if tool == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.tools[tool.Name()]; exists {
		return
	}
	r.tools[tool.Name()] = tool
}

// GetTool 获取指定工具。
func (r *ToolRegistry) GetTool(name string) (Tool, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	tool, ok := r.tools[name]
	if !ok {
		return nil, fmt.Errorf("tool not found: %s", name)
	}
	return tool, nil
}

// ListTools 按名称字母顺序返回工具名称。
func (r *ToolRegistry) ListTools() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.tools))
	for name := range r.tools {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// GetFunctionDefinitions 返回稳定排序的模型工具定义。
func (r *ToolRegistry) GetFunctionDefinitions() []ToolDefinition {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.tools))
	for name := range r.tools {
		names = append(names, name)
	}
	sort.Strings(names)
	definitions := make([]ToolDefinition, 0, len(names))
	for _, name := range names {
		tool := r.tools[name]
		definitions = append(definitions, ToolDefinition{
			Name: tool.Name(), Description: tool.Description(), Parameters: tool.Parameters(),
		})
	}
	return definitions
}

// ExecuteTool 修复、转换、校验并执行一个工具。
func (r *ToolRegistry) ExecuteTool(ctx context.Context, name string, args json.RawMessage) (*ToolResult, error) {
	tool, err := r.GetTool(name)
	if err != nil {
		return &ToolResult{Success: false, Error: err.Error()}, err
	}
	prepared, err := PrepareArgs(tool, args)
	if err != nil {
		result := &ToolResult{Success: false, Error: err.Error()}
		if errors.Is(err, errTruncatedArgs) {
			return result, err
		}
		return result, nil
	}
	return r.ExecutePrepared(ctx, tool, prepared)
}

func PrepareArgs(tool Tool, args json.RawMessage) (json.RawMessage, error) {
	repaired, truncated := RepairJSONDetail(string(args))
	if truncated {
		return nil, errTruncatedArgs
	}
	args = CastParams(json.RawMessage(repaired), tool.Parameters())
	if validation := ValidateParams(args, tool.Parameters()); len(validation) > 0 {
		return nil, errors.New(FormatValidationErrors(validation))
	}
	return args, nil
}

func (r *ToolRegistry) ExecutePrepared(ctx context.Context, tool Tool, args json.RawMessage) (*ToolResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return &ToolResult{Success: false, Error: err.Error()}, err
	}
	r.mu.RLock()
	limit := r.maxRunes
	r.mu.RUnlock()
	if limit <= 0 {
		limit = DefaultMaxToolOutput
	}
	result, execErr := executeRecovered(ctx, tool, args)
	if result == nil {
		errMsg := "tool returned no result"
		if execErr != nil {
			errMsg = execErr.Error()
		}
		result = &ToolResult{Success: false, Error: errMsg}
	}
	if execErr != nil {
		result.Success = false
		if result.Error == "" {
			result.Error = execErr.Error()
		}
	}
	if utf8.RuneCountInString(result.Output) > limit {
		result.Output = TruncateToolOutput(result.Output, limit)
	}
	if utf8.RuneCountInString(result.Error) > limit {
		result.Error = TruncateToolOutput(result.Error, limit)
	}
	return result, execErr
}

func executeRecovered(ctx context.Context, tool Tool, args json.RawMessage) (result *ToolResult, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			slog.ErrorContext(ctx, "agent tool panic", "tool", tool.Name(), "panic", recovered, "stack", string(debug.Stack()))
			err = fmt.Errorf("tool %s failed with an internal error", tool.Name())
			result = &ToolResult{Success: false, Error: err.Error()}
		}
	}()
	return tool.Execute(ctx, args)
}

// ConcurrentSafe 返回工具的并发执行属性，未声明时默认允许并发。
func (r *ToolRegistry) ConcurrentSafe(name string) bool {
	tool, err := r.GetTool(name)
	if err != nil {
		return false
	}
	if value, ok := tool.(ConcurrentTool); ok {
		return value.ConcurrentSafe()
	}
	return true
}

// RequiresApproval 返回工具是否需要人工审批。
func (r *ToolRegistry) RequiresApproval(name string) bool {
	tool, err := r.GetTool(name)
	if err != nil {
		return false
	}
	value, ok := tool.(ApprovalTool)
	return ok && value.RequiresApproval()
}

// CanonicalArgs 生成稳定的参数签名，供重复调用拦截使用。
func CanonicalArgs(args json.RawMessage) string {
	var value any
	if json.Unmarshal(args, &value) != nil {
		return strings.TrimSpace(string(args))
	}
	encoded, err := marshalCanonical(value)
	if err != nil {
		return strings.TrimSpace(string(args))
	}
	return string(encoded)
}

func marshalCanonical(value any) ([]byte, error) {
	switch current := value.(type) {
	case map[string]any:
		keys := make([]string, 0, len(current))
		for key := range current {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		var builder strings.Builder
		builder.WriteByte('{')
		for i, key := range keys {
			if i > 0 {
				builder.WriteByte(',')
			}
			keyJSON, _ := json.Marshal(key)
			builder.Write(keyJSON)
			builder.WriteByte(':')
			encoded, err := marshalCanonical(current[key])
			if err != nil {
				return nil, err
			}
			builder.Write(encoded)
		}
		builder.WriteByte('}')
		return []byte(builder.String()), nil
	case []any:
		parts := make([][]byte, len(current))
		for i, item := range current {
			encoded, err := marshalCanonical(item)
			if err != nil {
				return nil, err
			}
			parts[i] = encoded
		}
		values := make([]string, len(parts))
		for i, part := range parts {
			values[i] = string(part)
		}
		return []byte("[" + strings.Join(values, ",") + "]"), nil
	default:
		return json.Marshal(value)
	}
}
