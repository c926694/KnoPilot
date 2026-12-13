package model

import (
	"encoding/json"
	"time"

	"github.com/pgvector/pgvector-go"
)

const (
	VisibilityTenant  = "tenant"
	VisibilityPrivate = "private"
)

type KnowledgeBaseSettings struct {
	Name            string  `json:"name" db:"name"`
	Description     string  `json:"description" db:"description"`
	Visibility      string  `json:"visibility" db:"visibility"`
	ParentChunkSize int     `json:"parent_chunk_size" db:"parent_chunk_size"`
	ChunkSize       int     `json:"chunk_size" db:"chunk_size"`
	ChunkOverlap    int     `json:"chunk_overlap" db:"chunk_overlap"`
	EmbeddingModel  string  `json:"embedding_model" db:"embedding_model"`
	VectorWeight    float64 `json:"vector_weight" db:"vector_weight"`
	KeywordWeight   float64 `json:"keyword_weight" db:"keyword_weight"`
	RerankEnabled   bool    `json:"rerank_enabled" db:"rerank_enabled"`
	RerankTopK      int     `json:"rerank_top_k" db:"rerank_top_k"`
	ScoreThreshold  float64 `json:"score_threshold" db:"score_threshold"`
}

func DefaultKnowledgeBaseSettings() KnowledgeBaseSettings {
	return KnowledgeBaseSettings{
		Visibility:      VisibilityTenant,
		ParentChunkSize: 1200,
		ChunkSize:       400,
		ChunkOverlap:    80,
		EmbeddingModel:  "local-hash-384",
		VectorWeight:    0.65,
		KeywordWeight:   0.35,
		RerankEnabled:   true,
		RerankTopK:      6,
		ScoreThreshold:  0.05,
	}
}

type KnowledgeBase struct {
	ID          string `json:"id" db:"id"`
	TenantID    string `json:"tenant_id" db:"tenant_id"`
	OwnerUserID string `json:"owner_user_id" db:"owner_user_id"`
	KnowledgeBaseSettings
	CreatedAt time.Time `json:"created_at" db:"created_at"`
	UpdatedAt time.Time `json:"updated_at" db:"updated_at"`
}

type KnowledgeBaseSummary struct {
	KnowledgeBase
	DocumentCount int64 `json:"document_count"`
	ChunkCount    int64 `json:"chunk_count"`
}

type Document struct {
	ID               string    `json:"id" db:"id"`
	TenantID         string    `json:"tenant_id" db:"tenant_id"`
	KBID             string    `json:"kb_id" db:"kb_id"`
	UploaderUserID   string    `json:"uploader_user_id" db:"uploader_user_id"`
	Filename         string    `json:"filename" db:"filename"`
	FileExt          string    `json:"file_ext" db:"file_ext"`
	MIMEType         string    `json:"mime_type" db:"mime_type"`
	FileSize         int64     `json:"file_size" db:"file_size"`
	FileHash         string    `json:"file_hash" db:"file_hash"`
	StorageKey       string    `json:"storage_key" db:"storage_key"`
	Status           string    `json:"status" db:"status"`
	ErrorMessage     string    `json:"error_message" db:"error_message"`
	PageCount        int       `json:"page_count" db:"page_count"`
	ParentChunkCount int       `json:"parent_chunk_count" db:"parent_chunk_count"`
	ChildChunkCount  int       `json:"child_chunk_count" db:"child_chunk_count"`
	Summary          string    `json:"summary" db:"summary"`
	Version          int       `json:"version" db:"version"`
	CreatedAt        time.Time `json:"created_at" db:"created_at"`
	UpdatedAt        time.Time `json:"updated_at" db:"updated_at"`
}

type DocumentChunk struct {
	ID            string           `json:"id" db:"id"`
	TenantID      string           `json:"tenant_id" db:"tenant_id"`
	KBID          string           `json:"kb_id" db:"kb_id"`
	DocID         string           `json:"doc_id" db:"doc_id"`
	ParentChunkID string           `json:"parent_chunk_id" db:"parent_chunk_id"`
	ChunkType     string           `json:"chunk_type" db:"chunk_type"`
	ChunkIndex    int              `json:"chunk_index" db:"chunk_index"`
	Content       string           `json:"content" db:"content"`
	HeadingPath   string           `json:"heading_path" db:"heading_path"`
	PageNum       int              `json:"page_num" db:"page_num"`
	StartOffset   int              `json:"start_offset" db:"start_offset"`
	EndOffset     int              `json:"end_offset" db:"end_offset"`
	Visibility    string           `json:"visibility" db:"visibility"`
	OwnerUserID   string           `json:"owner_user_id" db:"owner_user_id"`
	Metadata      json.RawMessage  `json:"metadata" db:"metadata"`
	TSV           *string          `json:"-" db:"tsv"`
	Embedding     *pgvector.Vector `json:"-" db:"embedding"`
	TokenCount    int              `json:"token_count" db:"token_count"`
	CreatedAt     time.Time        `json:"created_at" db:"created_at"`
	UpdatedAt     time.Time        `json:"updated_at" db:"updated_at"`
}
