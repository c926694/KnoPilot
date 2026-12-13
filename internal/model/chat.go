package model

import (
	"encoding/json"
	"time"
)

type ChatSession struct {
	ID                  string    `json:"id" db:"id"`
	TenantID            string    `json:"tenant_id" db:"tenant_id"`
	UserID              string    `json:"user_id" db:"user_id"`
	Title               string    `json:"title" db:"title"`
	KBIDs               []string  `json:"kb_ids" db:"kb_ids"`
	CompactionSummary   string    `json:"compaction_summary" db:"compaction_summary"`
	CompactedUntilMsgID string    `json:"compacted_until_msg_id" db:"compacted_until_msg_id"`
	CreatedAt           time.Time `json:"created_at" db:"created_at"`
	UpdatedAt           time.Time `json:"updated_at" db:"updated_at"`
}

type ChatMessage struct {
	ID               string          `json:"id" db:"id"`
	TenantID         string          `json:"tenant_id" db:"tenant_id"`
	SessionID        string          `json:"session_id" db:"session_id"`
	Role             string          `json:"role" db:"role"`
	Content          string          `json:"content" db:"content"`
	Citations        []Citation      `json:"citations" db:"citations"`
	AgentSteps       json.RawMessage `json:"agent_steps" db:"agent_steps"`
	TraceID          string          `json:"trace_id" db:"trace_id"`
	PromptTokens     int             `json:"prompt_tokens" db:"prompt_tokens"`
	CompletionTokens int             `json:"completion_tokens" db:"completion_tokens"`
	CreatedAt        time.Time       `json:"created_at" db:"created_at"`
}

type Citation struct {
	Index       int     `json:"index"`
	KBID        string  `json:"kb_id"`
	KBName      string  `json:"kb_name"`
	DocID       string  `json:"doc_id"`
	DocName     string  `json:"doc_name"`
	ChunkID     string  `json:"chunk_id"`
	PageNum     int     `json:"page_num"`
	HeadingPath string  `json:"heading_path"`
	StartOffset int     `json:"start_offset"`
	EndOffset   int     `json:"end_offset"`
	Snippet     string  `json:"snippet"`
	Score       float64 `json:"score"`
}

type AgentApproval struct {
	ID           string          `json:"id" db:"id"`
	TenantID     string          `json:"tenant_id" db:"tenant_id"`
	UserID       string          `json:"user_id" db:"user_id"`
	SessionID    string          `json:"session_id" db:"session_id"`
	TraceID      string          `json:"trace_id" db:"trace_id"`
	ToolName     string          `json:"tool_name" db:"tool_name"`
	ToolArgs     json.RawMessage `json:"tool_args" db:"tool_args"`
	Reason       string          `json:"reason" db:"reason"`
	Status       string          `json:"status" db:"status"`
	DecisionNote string          `json:"decision_note" db:"decision_note"`
	ResolvedBy   string          `json:"resolved_by" db:"resolved_by"`
	ResolvedAt   *time.Time      `json:"resolved_at" db:"resolved_at"`
	CreatedAt    time.Time       `json:"created_at" db:"created_at"`
}
