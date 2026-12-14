package tools

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/chenpeng/knopilot/internal/agent/collaboration"
)

type collabArgs struct {
	TaskName string `json:"task_name"`
	Role     string `json:"role"`
	Prompt   string `json:"prompt"`
	Target   string `json:"target"`
	To       string `json:"to"`
	Content  string `json:"content"`
	Message  string `json:"message"`
	Timeout  int    `json:"timeout_seconds"`
}

func RegisterCollaborationTools(registry *ToolRegistry, rt *collaboration.Runtime, scope collaboration.Scope, executor collaboration.ChildExecutor, isChild bool, childName string) {
	scope.KBIDs = slices.Clone(scope.KBIDs)
	register := func(name, description, schema, key string, action func(context.Context, collabArgs) (any, error)) {
		base := NewBaseTool(name, description, json.RawMessage(schema))
		base.Concurrent = name == "list_agents"
		registry.RegisterTool(callable{base, func(ctx context.Context, raw json.RawMessage) (*ToolResult, error) {
			var args collabArgs
			if err := json.Unmarshal(raw, &args); err != nil {
				return nil, err
			}
			data, err := action(ctx, args)
			if err != nil {
				return nil, err
			}
			output, err := json.Marshal(data)
			if err != nil {
				return nil, err
			}
			return &ToolResult{Success: true, Output: string(output), Data: map[string]any{key: data}}, nil
		}})
	}
	if isChild {
		register("send_message", "向父 Agent 汇报进展", `{"type":"object","properties":{"to":{"type":"string","enum":["/root"]},"content":{"type":"string","minLength":1}},"required":["content"]}`, "message", func(ctx context.Context, a collabArgs) (any, error) {
			if a.To != "" && a.To != collaboration.Root {
				return nil, errors.New("子任务只能向 /root 发送消息")
			}
			return rt.SendMessage(ctx, scope, childName, collaboration.Root, a.Content)
		})
		return
	}
	register("spawn_agent", "派发独立子任务，task_name 使用小写字母开头，最多 48 个小写字母、数字或下划线", `{"type":"object","properties":{"task_name":{"type":"string","pattern":"^[a-z][a-z0-9_]{0,47}$"},"role":{"type":"string"},"prompt":{"type":"string","minLength":1}},"required":["task_name","prompt"]}`, "run", func(ctx context.Context, a collabArgs) (any, error) {
		return rt.Spawn(ctx, scope, executor, a.TaskName, a.Role, a.Prompt)
	})
	register("list_agents", "查询当前协作组的任务状态和结果", `{"type":"object","properties":{}}`, "runs", func(ctx context.Context, a collabArgs) (any, error) { return rt.Members(ctx, scope) })
	register("send_message", "按任务名称发送指导消息", `{"type":"object","properties":{"to":{"type":"string"},"content":{"type":"string","minLength":1}},"required":["to","content"]}`, "message", func(ctx context.Context, a collabArgs) (any, error) {
		return rt.SendMessage(ctx, scope, collaboration.Root, a.To, a.Content)
	})
	register("followup_task", "按任务名称或运行 ID 继续追问，执行期间转为指导消息", `{"type":"object","properties":{"target":{"type":"string"},"message":{"type":"string","minLength":1}},"required":["target","message"]}`, "run", func(ctx context.Context, a collabArgs) (any, error) {
		return rt.Followup(ctx, scope, executor, a.Target, a.Message)
	})
	register("wait_agent", "等待子任务结束或收到汇报，默认等待 30 秒", `{"type":"object","properties":{"timeout_seconds":{"type":"integer","minimum":1,"maximum":60}}}`, "snapshot", func(ctx context.Context, a collabArgs) (any, error) {
		return rt.Wait(ctx, scope, time.Duration(a.Timeout)*time.Second)
	})
	register("interrupt_agent", "按任务名称或运行 ID 中断当前组内的子任务", `{"type":"object","properties":{"target":{"type":"string"}},"required":["target"]}`, "run", func(ctx context.Context, a collabArgs) (any, error) {
		runs, err := rt.Members(ctx, scope)
		if err != nil {
			return nil, err
		}
		for _, v := range runs {
			if v.TaskName == a.Target || v.ID == a.Target {
				return rt.Interrupt(ctx, scope.TenantID, scope.UserID, scope.ParentSessionID, v.ID)
			}
		}
		return nil, errors.New("当前组中没有该任务")
	})
}
