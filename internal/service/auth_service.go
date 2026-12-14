package service

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/chenpeng/knopilot/internal/llm"
	"github.com/chenpeng/knopilot/internal/model"
	"github.com/chenpeng/knopilot/internal/pkg/auth"
	"github.com/chenpeng/knopilot/internal/repository"
)

var (
	ErrEmptyCredentials   = errors.New("账号和密码不能为空")
	ErrInvalidCredentials = errors.New("账号或密码错误")
	ErrUsernameTaken      = errors.New("当前工作空间已存在该账号")
	ErrNotFound           = errors.New("未找到资源")
	ErrForbidden          = errors.New("没有操作权限")
)

type RegisterInput struct {
	Username   string `json:"username"`
	Password   string `json:"password"`
	TenantID   string `json:"tenant_id"`
	TenantName string `json:"tenant_name"`
}

type LoginInput struct {
	Username string `json:"username"`
	Password string `json:"password"`
	TenantID string `json:"tenant_id"`
}

type Account struct {
	User   model.User   `json:"user"`
	Tenant model.Tenant `json:"tenant"`
}

type AuthResult struct {
	Token string `json:"token"`
	Account
}

type AuthService struct {
	pool      *pgxpool.Pool
	tenants   *repository.TenantRepository
	users     *repository.UserRepository
	jwt       *auth.JWT
	providers *llm.ProviderResolver
}

func NewAuthService(pool *pgxpool.Pool, jwt *auth.JWT, providers ...*llm.ProviderResolver) *AuthService {
	tenants := repository.NewTenantRepository(pool)
	var resolver *llm.ProviderResolver
	if len(providers) > 0 {
		resolver = providers[0]
	} else {
		resolver = llm.NewProviderResolver(tenants, llm.StorageEmbeddingDim)
	}
	return &AuthService{
		pool:      pool,
		tenants:   tenants,
		users:     repository.NewUserRepository(pool),
		jwt:       jwt,
		providers: resolver,
	}
}

func (s *AuthService) GetTenantRuntimeStatus(ctx context.Context, tenantID string) (llm.RuntimeStatus, error) {
	return s.providers.Inspect(ctx, tenantID)
}

func (s *AuthService) SeedDefaultAdmin(ctx context.Context) error {
	_, err := s.users.GetByUsername(ctx, model.DefaultTenantID, "admin")
	if err == nil {
		return nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}

	hash, err := auth.HashPassword("admin")
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tenants := repository.NewTenantRepository(tx)
		if _, err := tenants.CreateIfAbsent(ctx, model.DefaultTenantID, "默认工作空间"); err != nil {
			return err
		}
		users := repository.NewUserRepository(tx)
		_, err := users.Create(ctx, model.User{
			ID:           uuid.NewString(),
			TenantID:     model.DefaultTenantID,
			Username:     "admin",
			PasswordHash: hash,
			Role:         model.RoleAdmin,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
}

func (s *AuthService) Register(ctx context.Context, input RegisterInput) (AuthResult, error) {
	if strings.TrimSpace(input.Username) == "" || strings.TrimSpace(input.Password) == "" {
		return AuthResult{}, ErrEmptyCredentials
	}

	hash, err := auth.HashPassword(input.Password)
	if err != nil {
		return AuthResult{}, err
	}
	tenantID := strings.TrimSpace(input.TenantID)
	tenantName := strings.TrimSpace(input.TenantName)
	if tenantID == "" {
		tenantID = model.DefaultTenantID
		if tenantName != "" {
			tenantID = uuid.NewString()
		}
	}

	var user model.User
	var tenant model.Tenant
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tenants := repository.NewTenantRepository(tx)
		role := model.RoleMember
		if tenantID != model.DefaultTenantID && tenantName != "" {
			// 只有创建工作空间的账号成为管理员。
			created, err := tenants.CreateIfAbsent(ctx, tenantID, tenantName)
			if err != nil {
				return err
			}
			if created {
				role = model.RoleAdmin
			}
		}

		var err error
		tenant, err = tenants.Get(ctx, tenantID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}

		users := repository.NewUserRepository(tx)
		user, err = users.Create(ctx, model.User{
			ID:           uuid.NewString(),
			TenantID:     tenantID,
			Username:     input.Username,
			PasswordHash: hash,
			Role:         role,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrUsernameTaken
		}
		return err
	})
	if err != nil {
		return AuthResult{}, err
	}

	// 注册成功后签发用户及其工作空间的访问凭证。
	return s.authResult(user, tenant)
}

func (s *AuthService) Login(ctx context.Context, input LoginInput) (AuthResult, error) {
	if strings.TrimSpace(input.Username) == "" || strings.TrimSpace(input.Password) == "" {
		return AuthResult{}, ErrEmptyCredentials
	}

	tenantID := strings.TrimSpace(input.TenantID)
	if tenantID == "" {
		tenantID = model.DefaultTenantID
	}
	user, err := s.users.GetByUsername(ctx, tenantID, input.Username)
	if errors.Is(err, pgx.ErrNoRows) {
		return AuthResult{}, ErrInvalidCredentials
	}
	if err != nil {
		return AuthResult{}, err
	}
	if !auth.CheckPassword(user.PasswordHash, input.Password) {
		return AuthResult{}, ErrInvalidCredentials
	}

	tenant, err := s.tenants.Get(ctx, tenantID)
	if err != nil {
		return AuthResult{}, err
	}

	// 签发当前账号和工作空间对应的 JWT。
	return s.authResult(user, tenant)
}

func (s *AuthService) GetMe(ctx context.Context, tenantID, userID string) (Account, error) {
	user, err := s.users.Get(ctx, tenantID, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Account{}, ErrNotFound
	}
	if err != nil {
		return Account{}, err
	}

	tenant, err := s.tenants.Get(ctx, tenantID)
	tenant.ModelConfig = nil
	return Account{User: user, Tenant: tenant}, err
}

func (s *AuthService) GetTenantSettings(ctx context.Context, tenantID string) (model.ModelConfig, error) {
	tenant, err := s.tenants.Get(ctx, tenantID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}

	// 租户配置响应仅返回 API Key 的掩码。
	return maskedConfig(tenant.ModelConfig), nil
}

func (s *AuthService) UpdateTenantSettings(ctx context.Context, tenantID, role string, config model.ModelConfig) (model.ModelConfig, error) {
	if role != model.RoleAdmin {
		return nil, ErrForbidden
	}

	changes := make(model.ModelConfig, len(config))
	// 忽略空白密钥和响应中的掩码，数据库合并配置时保留原值。
	for field, value := range config {
		if isAPIKey(field) && (strings.TrimSpace(value) == "" || value == model.APIKeyMask) {
			continue
		}
		changes[field] = value
	}

	result, err := s.tenants.UpdateModelConfig(ctx, tenantID, changes)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}

	// 更新后的响应同样使用 API Key 掩码。
	return maskedConfig(result), nil
}

func (s *AuthService) authResult(user model.User, tenant model.Tenant) (AuthResult, error) {
	token, err := s.jwt.Sign(user)
	tenant.ModelConfig = nil
	return AuthResult{Token: token, Account: Account{User: user, Tenant: tenant}}, err
}

func maskedConfig(config model.ModelConfig) model.ModelConfig {
	result := make(model.ModelConfig, len(config))
	for field, value := range config {
		if isAPIKey(field) && value != "" {
			value = model.APIKeyMask
		}
		result[field] = value
	}
	return result
}

func isAPIKey(field string) bool {
	return strings.HasSuffix(strings.ToLower(field), "api_key")
}
