package model

import (
	"encoding/json"
	"time"
)

type AgentTrace struct {
	ID               string    `json:"id" db:"id"`
	TenantID         string    `json:"tenant_id" db:"tenant_id"`
	UserID           string    `json:"user_id" db:"user_id"`
	SessionID        string    `json:"session_id" db:"session_id"`
	MessageID        string    `json:"message_id" db:"message_id"`
	Query            string    `json:"query" db:"query"`
	FinalAnswer      string    `json:"final_answer" db:"final_answer"`
	Status           string    `json:"status" db:"status"`
	ErrorMessage     string    `json:"error_message" db:"error_message"`
	StepCount        int       `json:"step_count" db:"step_count"`
	PromptTokens     int       `json:"prompt_tokens" db:"prompt_tokens"`
	CompletionTokens int       `json:"completion_tokens" db:"completion_tokens"`
	TotalTokens      int       `json:"total_tokens" db:"total_tokens"`
	DurationMS       int64     `json:"duration_ms" db:"duration_ms"`
	CreatedAt        time.Time `json:"created_at" db:"created_at"`
}

type AgentTraceSpan struct {
	ID               string          `json:"id" db:"id"`
	TenantID         string          `json:"tenant_id" db:"tenant_id"`
	TraceID          string          `json:"trace_id" db:"trace_id"`
	SessionID        string          `json:"session_id" db:"session_id"`
	Seq              int             `json:"seq" db:"seq"`
	Iteration        int             `json:"iteration" db:"iteration"`
	SpanType         string          `json:"span_type" db:"span_type"`
	Name             string          `json:"name" db:"name"`
	InputData        json.RawMessage `json:"input_data" db:"input_data"`
	OutputData       json.RawMessage `json:"output_data" db:"output_data"`
	PromptTokens     int             `json:"prompt_tokens" db:"prompt_tokens"`
	CompletionTokens int             `json:"completion_tokens" db:"completion_tokens"`
	DurationMS       int64           `json:"duration_ms" db:"duration_ms"`
	Status           string          `json:"status" db:"status"`
	ErrorMessage     string          `json:"error_message" db:"error_message"`
	CreatedAt        time.Time       `json:"created_at" db:"created_at"`
}
