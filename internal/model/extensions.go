package model

import "time"

type SandboxExecution struct {
	ID            string    `json:"id" db:"id"`
	TenantID      string    `json:"tenant_id" db:"tenant_id"`
	UserID        string    `json:"user_id" db:"user_id"`
	SessionID     string    `json:"session_id" db:"session_id"`
	ToolName      string    `json:"tool_name" db:"tool_name"`
	Command       string    `json:"command" db:"command"`
	WorkDir       string    `json:"work_dir" db:"work_dir"`
	TargetPath    string    `json:"target_path" db:"target_path"`
	ExitCode      int       `json:"exit_code" db:"exit_code"`
	StdoutPreview string    `json:"stdout_preview" db:"stdout_preview"`
	StderrPreview string    `json:"stderr_preview" db:"stderr_preview"`
	DurationMS    int64     `json:"duration_ms" db:"duration_ms"`
	Status        string    `json:"status" db:"status"`
	ErrorMessage  string    `json:"error_message" db:"error_message"`
	CreatedAt     time.Time `json:"created_at" db:"created_at"`
}

type CollabRun struct {
	ID               string    `json:"id" db:"id"`
	TenantID         string    `json:"tenant_id" db:"tenant_id"`
	UserID           string    `json:"user_id" db:"user_id"`
	ParentSessionID  string    `json:"parent_session_id" db:"parent_session_id"`
	ParentTraceID    string    `json:"parent_trace_id" db:"parent_trace_id"`
	GroupID          string    `json:"group_id" db:"group_id"`
	TaskName         string    `json:"task_name" db:"task_name"`
	Role             string    `json:"role" db:"role"`
	Prompt           string    `json:"prompt" db:"prompt"`
	KBIDs            []string  `json:"kb_ids" db:"kb_ids"`
	Status           string    `json:"status" db:"status"`
	ResultSummary    string    `json:"result_summary" db:"result_summary"`
	ErrorMessage     string    `json:"error_message" db:"error_message"`
	Iterations       int       `json:"iterations" db:"iterations"`
	PromptTokens     int       `json:"prompt_tokens" db:"prompt_tokens"`
	CompletionTokens int       `json:"completion_tokens" db:"completion_tokens"`
	DurationMS       int64     `json:"duration_ms" db:"duration_ms"`
	CreatedAt        time.Time `json:"created_at" db:"created_at"`
	UpdatedAt        time.Time `json:"updated_at" db:"updated_at"`
}

type CollabMessage struct {
	ID              string    `json:"id" db:"id"`
	TenantID        string    `json:"tenant_id" db:"tenant_id"`
	ParentSessionID string    `json:"parent_session_id" db:"parent_session_id"`
	GroupID         string    `json:"group_id" db:"group_id"`
	FromMember      string    `json:"from_member" db:"from_member"`
	ToMember        string    `json:"to_member" db:"to_member"`
	Content         string    `json:"content" db:"content"`
	Consumed        bool      `json:"consumed" db:"consumed"`
	CreatedAt       time.Time `json:"created_at" db:"created_at"`
}

type WikiPage struct {
	ID            string    `json:"id" db:"id"`
	TenantID      string    `json:"tenant_id" db:"tenant_id"`
	KBID          string    `json:"kb_id" db:"kb_id"`
	Slug          string    `json:"slug" db:"slug"`
	Title         string    `json:"title" db:"title"`
	PageType      string    `json:"page_type" db:"page_type"`
	FolderPath    string    `json:"folder_path" db:"folder_path"`
	Status        string    `json:"status" db:"status"`
	Summary       string    `json:"summary" db:"summary"`
	Content       string    `json:"content" db:"content"`
	SourceDocIDs  []string  `json:"source_doc_ids" db:"source_doc_ids"`
	OutboundLinks []string  `json:"outbound_links" db:"outbound_links"`
	Version       int       `json:"version" db:"version"`
	CreatedBy     string    `json:"created_by" db:"created_by"`
	UpdatedBy     string    `json:"updated_by" db:"updated_by"`
	CreatedAt     time.Time `json:"created_at" db:"created_at"`
	UpdatedAt     time.Time `json:"updated_at" db:"updated_at"`
}

type WikiRevision struct {
	ID            string    `json:"id" db:"id"`
	TenantID      string    `json:"tenant_id" db:"tenant_id"`
	KBID          string    `json:"kb_id" db:"kb_id"`
	PageID        string    `json:"page_id" db:"page_id"`
	Version       int       `json:"version" db:"version"`
	Title         string    `json:"title" db:"title"`
	Content       string    `json:"content" db:"content"`
	ChangeSummary string    `json:"change_summary" db:"change_summary"`
	EditorID      string    `json:"editor_id" db:"editor_id"`
	EditorName    string    `json:"editor_name" db:"editor_name"`
	CreatedAt     time.Time `json:"created_at" db:"created_at"`
}

type WikiIssue struct {
	ID             string    `json:"id" db:"id"`
	TenantID       string    `json:"tenant_id" db:"tenant_id"`
	KBID           string    `json:"kb_id" db:"kb_id"`
	PageID         string    `json:"page_id" db:"page_id"`
	PageSlug       string    `json:"page_slug" db:"page_slug"`
	IssueType      string    `json:"issue_type" db:"issue_type"`
	Severity       string    `json:"severity" db:"severity"`
	Title          string    `json:"title" db:"title"`
	Description    string    `json:"description" db:"description"`
	Status         string    `json:"status" db:"status"`
	ResolutionNote string    `json:"resolution_note" db:"resolution_note"`
	CreatedBy      string    `json:"created_by" db:"created_by"`
	CreatedAt      time.Time `json:"created_at" db:"created_at"`
	UpdatedAt      time.Time `json:"updated_at" db:"updated_at"`
}
