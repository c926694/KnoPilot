package tools

import (
	"context"
	"encoding/json"
	"time"

	"github.com/chenpeng/knopilot/internal/sandbox"
)

type sandboxTool struct {
	BaseTool
	mgr   *sandbox.Manager
	scope sandbox.Scope
}

func RegisterSandboxTools(registry *ToolRegistry, mgr *sandbox.Manager, tenantID, userID, sessionID string) {
	scope := sandbox.Scope{TenantID: tenantID, UserID: userID, SessionID: sessionID}
	for _, base := range []BaseTool{
		NewBaseTool("shell_exec", "在会话目录执行 Shell 命令，默认超时 30 秒，返回退出码、标准输出和标准错误。", json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"},"work_dir":{"type":"string"},"timeout_sec":{"type":"integer","minimum":1,"maximum":120}},"required":["command"]}`)),
		NewBaseTool("sandbox_ls", "列出会话目录中的文件，path 默认为当前目录。", json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`)),
		NewBaseTool("sandbox_write", "创建或覆盖会话文件，append 为 true 时追加内容。", json.RawMessage(`{"type":"object","properties":{"path":{"type":"string","minLength":1},"content":{"type":"string"},"append":{"type":"boolean"}},"required":["path","content"]}`)),
		NewBaseTool("sandbox_edit", "替换文件中唯一匹配的文本。", json.RawMessage(`{"type":"object","properties":{"path":{"type":"string","minLength":1},"old_text":{"type":"string","minLength":1},"new_text":{"type":"string"}},"required":["path","old_text","new_text"]}`)),
		NewBaseTool("sandbox_diff", "逐行比较当前文件与建议内容。", json.RawMessage(`{"type":"object","properties":{"path":{"type":"string","minLength":1},"new_content":{"type":"string"}},"required":["path","new_content"]}`)),
	} {
		base.Concurrent = base.Name() == "sandbox_ls" || base.Name() == "sandbox_diff"
		registry.RegisterTool(&sandboxTool{BaseTool: base, mgr: mgr, scope: scope})
	}
}
func (t *sandboxTool) Execute(ctx context.Context, args json.RawMessage) (*ToolResult, error) {
	var input struct {
		Command    string `json:"command"`
		WorkDir    string `json:"work_dir"`
		TimeoutSec int    `json:"timeout_sec"`
		Path       string `json:"path"`
		Content    string `json:"content"`
		Append     bool   `json:"append"`
		OldText    string `json:"old_text"`
		NewText    string `json:"new_text"`
		NewContent string `json:"new_content"`
	}
	if err := json.Unmarshal(args, &input); err != nil {
		return nil, err
	}
	var value any
	var err error
	switch t.Name() {
	case "shell_exec":
		value, err = t.mgr.Exec(ctx, t.scope, input.Command, input.WorkDir, time.Duration(input.TimeoutSec)*time.Second)
	case "sandbox_ls":
		value, err = t.mgr.ListFiles(ctx, t.scope, input.Path)
	case "sandbox_write":
		value, err = t.mgr.WriteFile(ctx, t.scope, input.Path, input.Content, input.Append)
	case "sandbox_edit":
		value, err = t.mgr.EditFile(ctx, t.scope, input.Path, input.OldText, input.NewText)
	case "sandbox_diff":
		value, err = t.mgr.DiffFile(ctx, t.scope, input.Path, input.NewContent)
	}
	if err != nil {
		return &ToolResult{Error: err.Error()}, err
	}
	output, ok := value.(string)
	if !ok {
		data, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		output = string(data)
	}
	return &ToolResult{Success: true, Output: output, Data: map[string]any{"result": value}}, nil
}
