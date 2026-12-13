package model

import "time"

type MCPEndpoint struct {
	ID                 string     `json:"id" db:"id"`
	TenantID           string     `json:"tenant_id" db:"tenant_id"`
	OwnerUserID        string     `json:"owner_user_id" db:"owner_user_id"`
	Name               string     `json:"name" db:"name"`
	APIKeyHash         string     `json:"-" db:"api_key_hash"`
	APIKeyPrefix       string     `json:"api_key_prefix" db:"api_key_prefix"`
	AllowedKBIDs       []string   `json:"allowed_kb_ids" db:"allowed_kb_ids"`
	AllowedTools       []string   `json:"allowed_tools" db:"allowed_tools"`
	RateLimitPerMinute int        `json:"rate_limit_per_minute" db:"rate_limit_per_minute"`
	Enabled            bool       `json:"enabled" db:"enabled"`
	LastUsedAt         *time.Time `json:"last_used_at" db:"last_used_at"`
	CreatedAt          time.Time  `json:"created_at" db:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at" db:"updated_at"`
}
