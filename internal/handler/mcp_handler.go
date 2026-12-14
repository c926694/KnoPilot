package handler

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"net/http"
	"slices"
	"strings"

	"github.com/chenpeng/knopilot/internal/mcpserver"
	"github.com/chenpeng/knopilot/internal/model"
	"github.com/chenpeng/knopilot/internal/repository"
	"github.com/chenpeng/knopilot/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func RegisterMCPRoutes(root *gin.Engine, authenticated *gin.RouterGroup, repo *repository.MCPEndpointRepository, srv *mcpserver.Server) {
	h := mcpEndpointHandler{repo: repo}
	api := authenticated.Group("/mcp/endpoints")
	api.POST("", h.create)
	api.GET("", h.list)
	api.PUT("/:endpointId", h.update)
	api.DELETE("/:endpointId", h.delete)
	protocol := srv.AuthMiddleware(srv.Handler())
	root.Any("/mcp/:endpointId", func(c *gin.Context) {
		c.Request.SetPathValue("endpointId", c.Param("endpointId"))
		protocol.ServeHTTP(c.Writer, c.Request)
	})
}

type mcpEndpointHandler struct {
	repo *repository.MCPEndpointRepository
}

type mcpEndpointInput struct {
	Name               *string  `json:"name"`
	AllowedKBIDs       []string `json:"allowed_kb_ids"`
	AllowedTools       []string `json:"allowed_tools"`
	RateLimitPerMinute *int     `json:"rate_limit_per_minute"`
	Enabled            *bool    `json:"enabled"`
}

func (h mcpEndpointHandler) create(c *gin.Context) {
	name, limit, enabled := "", 60, true
	input := &mcpEndpointInput{Name: &name, RateLimitPerMinute: &limit, Enabled: &enabled,
		AllowedKBIDs: []string{}, AllowedTools: mcpserver.DefaultTools()}
	if !bindJSON(c, &input) || !validateMCPEndpointInput(c, input, true) {
		return
	}
	var random [32]byte
	rand.Read(random[:])
	key := "kp_mcp_" + hex.EncodeToString(random[:])
	hash := sha256.Sum256([]byte(key))
	endpoint, err := h.repo.Create(c.Request.Context(), model.MCPEndpoint{
		ID: uuid.NewString(), TenantID: c.GetString("tenant_id"), OwnerUserID: c.GetString("user_id"), Name: *input.Name,
		APIKeyHash: hex.EncodeToString(hash[:]), APIKeyPrefix: key[:15], AllowedKBIDs: input.AllowedKBIDs,
		AllowedTools: input.AllowedTools, RateLimitPerMinute: *input.RateLimitPerMinute, Enabled: *input.Enabled,
	})
	if err != nil {
		respond(c, http.StatusCreated, nil, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	type createdEndpoint struct {
		model.MCPEndpoint
		APIKey string `json:"api_key"`
	}
	c.JSON(http.StatusCreated, gin.H{"data": createdEndpoint{MCPEndpoint: endpoint, APIKey: key}})
}

func (h mcpEndpointHandler) list(c *gin.Context) {
	endpoints, err := h.repo.List(c.Request.Context(), c.GetString("tenant_id"))
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": endpoints, "total": len(endpoints)})
}

func (h mcpEndpointHandler) update(c *gin.Context) {
	var input *mcpEndpointInput
	if !bindJSON(c, &input) || !validateMCPEndpointInput(c, input, false) {
		return
	}
	endpoint, err := h.repo.Update(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"), c.Param("endpointId"),
		repository.MCPEndpointUpdate{Name: input.Name, AllowedKBIDs: input.AllowedKBIDs, AllowedTools: input.AllowedTools,
			RateLimitPerMinute: input.RateLimitPerMinute, Enabled: input.Enabled})
	respond(c, http.StatusOK, endpoint, mcpEndpointNotFound(err))
}

func (h mcpEndpointHandler) delete(c *gin.Context) {
	err := h.repo.Delete(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"), c.Param("endpointId"))
	if err != nil {
		respond(c, http.StatusNoContent, nil, mcpEndpointNotFound(err))
		return
	}
	c.Status(http.StatusNoContent)
}

func validateMCPEndpointInput(c *gin.Context, input *mcpEndpointInput, creating bool) bool {
	if input == nil || creating && (input.Name == nil || input.AllowedKBIDs == nil || input.AllowedTools == nil ||
		input.RateLimitPerMinute == nil || input.Enabled == nil) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "端点配置必须为 JSON 对象，配置字段不能为空值"})
		return false
	}
	if input.Name != nil {
		*input.Name = strings.TrimSpace(*input.Name)
		if *input.Name == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "MCP 端点名称不能为空"})
			return false
		}
	}
	if input.RateLimitPerMinute != nil && (*input.RateLimitPerMinute < 1 || *input.RateLimitPerMinute > math.MaxInt32) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "每分钟请求上限必须为有效的正整数"})
		return false
	}
	tools := mcpserver.DefaultTools()
	for _, tool := range input.AllowedTools {
		if !slices.Contains(tools, tool) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "端点配置包含未知 MCP 工具"})
			return false
		}
	}
	for _, id := range input.AllowedKBIDs {
		if strings.TrimSpace(id) == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "知识库 ID 不能为空"})
			return false
		}
	}
	return true
}

func mcpEndpointNotFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return service.ErrNotFound
	}
	return err
}
