package model

import (
	"time"

	"github.com/pgvector/pgvector-go"
)

type UserMemory struct {
	ID              string           `json:"id" db:"id"`
	TenantID        string           `json:"tenant_id" db:"tenant_id"`
	UserID          string           `json:"user_id" db:"user_id"`
	Category        string           `json:"category" db:"category"`
	Topic           string           `json:"topic" db:"topic"`
	Content         string           `json:"content" db:"content"`
	SourceSessionID string           `json:"source_session_id" db:"source_session_id"`
	Confirmed       bool             `json:"confirmed" db:"confirmed"`
	Embedding       *pgvector.Vector `json:"-" db:"embedding"`
	TSV             *string          `json:"-" db:"tsv"`
	CreatedAt       time.Time        `json:"created_at" db:"created_at"`
	UpdatedAt       time.Time        `json:"updated_at" db:"updated_at"`
}
