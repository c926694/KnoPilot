package model

import (
	"encoding/json"
	"time"
)

type EvalDataset struct {
	ID          string     `json:"id" db:"id"`
	TenantID    string     `json:"tenant_id" db:"tenant_id"`
	KBID        string     `json:"kb_id" db:"kb_id"`
	Name        string     `json:"name" db:"name"`
	Description string     `json:"description" db:"description"`
	Cases       []EvalCase `json:"cases" db:"cases"`
	CreatedBy   string     `json:"created_by" db:"created_by"`
	CreatedAt   time.Time  `json:"created_at" db:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at" db:"updated_at"`
}

type EvalCase struct {
	ID               string   `json:"id"`
	Query            string   `json:"query"`
	ExpectedAnswer   string   `json:"expected_answer"`
	ExpectedDocIDs   []string `json:"expected_doc_ids"`
	ExpectedChunkIDs []string `json:"expected_chunk_ids"`
}

type EvalRun struct {
	ID            string          `json:"id" db:"id"`
	TenantID      string          `json:"tenant_id" db:"tenant_id"`
	DatasetID     string          `json:"dataset_id" db:"dataset_id"`
	KBID          string          `json:"kb_id" db:"kb_id"`
	TopK          int             `json:"top_k" db:"top_k"`
	Status        string          `json:"status" db:"status"`
	VectorMetrics EvalMetrics     `json:"vector_metrics" db:"vector_metrics"`
	HybridMetrics EvalMetrics     `json:"hybrid_metrics" db:"hybrid_metrics"`
	CaseResults   json.RawMessage `json:"case_results" db:"case_results"`
	CreatedBy     string          `json:"created_by" db:"created_by"`
	CreatedAt     time.Time       `json:"created_at" db:"created_at"`
	CompletedAt   *time.Time      `json:"completed_at" db:"completed_at"`
}

type EvalMetrics struct {
	RecallAtK    float64 `json:"recall_at_k"`
	MRR          float64 `json:"mrr"`
	NDCG         float64 `json:"ndcg"`
	AvgLatencyMS float64 `json:"avg_latency_ms"`
}
