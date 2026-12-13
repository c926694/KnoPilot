package model

import "time"

const (
	DefaultTenantID = "default"
	RoleAdmin       = "admin"
	RoleMember      = "member"
	APIKeyMask      = "********"
)

// ModelConfig 使用 openai_base_url、openai_api_key 等与环境变量对应的字段名。
type ModelConfig map[string]string

type Tenant struct {
	ID          string      `json:"id" db:"id"`
	Name        string      `json:"name" db:"name"`
	ModelConfig ModelConfig `json:"model_config,omitempty" db:"model_config"`
	CreatedAt   time.Time   `json:"created_at" db:"created_at"`
	UpdatedAt   time.Time   `json:"updated_at" db:"updated_at"`
}

type User struct {
	ID           string    `json:"id" db:"id"`
	TenantID     string    `json:"tenant_id" db:"tenant_id"`
	Username     string    `json:"username" db:"username"`
	PasswordHash string    `json:"-" db:"password_hash"`
	Role         string    `json:"role" db:"role"`
	CreatedAt    time.Time `json:"created_at" db:"created_at"`
	UpdatedAt    time.Time `json:"updated_at" db:"updated_at"`
}
