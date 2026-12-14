package handler

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sync/errgroup"

	"github.com/chenpeng/knopilot/internal/agent/collaboration"
	"github.com/chenpeng/knopilot/internal/agent/hitl"
	"github.com/chenpeng/knopilot/internal/eval"
	"github.com/chenpeng/knopilot/internal/mcpserver"
	"github.com/chenpeng/knopilot/internal/memory"
	"github.com/chenpeng/knopilot/internal/middleware"
	"github.com/chenpeng/knopilot/internal/parser"
	"github.com/chenpeng/knopilot/internal/pkg/auth"
	"github.com/chenpeng/knopilot/internal/pkg/redis"
	"github.com/chenpeng/knopilot/internal/repository"
	"github.com/chenpeng/knopilot/internal/sandbox"
	"github.com/chenpeng/knopilot/internal/service"
	"github.com/chenpeng/knopilot/internal/trace"
	"github.com/chenpeng/knopilot/internal/wiki"
)

type AgentRoutes struct {
	Chat      *service.ChatService
	Chats     *repository.ChatRepository
	Memory    *memory.Service
	Trace     *trace.Service
	MCPRepo   *repository.MCPEndpointRepository
	MCPServer *mcpserver.Server
	Eval      *eval.Service
	Benchmark *eval.BenchmarkService
	Sandbox   *sandbox.Manager
	Wiki      *wiki.Service
	Collab    *collaboration.Runtime
}

func NewRouter(pool *pgxpool.Pool, cache *redis.Client, jwt *auth.JWT, accounts *service.AuthService, knowledge *service.KnowledgeBaseService, documents ...*service.DocumentService) *gin.Engine {
	var documentService *service.DocumentService
	if len(documents) > 0 {
		documentService = documents[0]
	}
	return newRouter(pool, cache, jwt, accounts, knowledge, documentService, nil)
}

func NewRouterWithAgent(pool *pgxpool.Pool, cache *redis.Client, jwt *auth.JWT, accounts *service.AuthService,
	knowledge *service.KnowledgeBaseService, documents *service.DocumentService, routes AgentRoutes) *gin.Engine {
	return newRouter(pool, cache, jwt, accounts, knowledge, documents, &routes)
}

func newRouter(pool *pgxpool.Pool, cache *redis.Client, jwt *auth.JWT, accounts *service.AuthService,
	knowledge *service.KnowledgeBaseService, documents *service.DocumentService, routes *AgentRoutes) *gin.Engine {
	router := gin.New()
	router.UseRawPath = true
	if err := router.SetTrustedProxies(nil); err != nil {
		panic(err)
	}
	router.Use(gin.Logger(), gin.CustomRecovery(func(c *gin.Context, recovered any) {
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "服务器内部错误"})
	}), middleware.CORS)

	router.GET("/healthz", func(c *gin.Context) {
		// 同时检查两个业务依赖，并沿用请求的取消信号。
		group, ctx := errgroup.WithContext(c.Request.Context())
		group.Go(func() error { return pool.Ping(ctx) })
		group.Go(func() error { return cache.Ping(ctx).Err() })
		if err := group.Wait(); err != nil {
			slog.Error("健康检查失败", "error", err)
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "基础服务暂不可用"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": gin.H{"status": "ok"}})
	})

	ah := authHandler{service: accounts}
	kh := knowledgeBaseHandler{service: knowledge}
	api := router.Group("/api/v1")
	credentials := api.Group("/auth", middleware.RateLimit(cache, "credentials", 60, time.Minute))
	credentials.POST("/register", ah.register)
	credentials.POST("/login", ah.login)

	authenticated := api.Group("", middleware.Authenticate(jwt), middleware.RateLimit(cache, "api", 240, time.Minute))
	authenticated.GET("/auth/me", ah.me)
	authenticated.GET("/tenant/settings", ah.getTenantSettings)
	authenticated.PUT("/tenant/settings", ah.updateTenantSettings)
	authenticated.GET("/tenant/runtime-status", ah.getTenantRuntimeStatus)
	authenticated.POST("/kbs", kh.create)
	authenticated.GET("/kbs", kh.list)
	authenticated.GET("/kbs/:kbId", kh.get)
	authenticated.PUT("/kbs/:kbId", kh.update)
	authenticated.DELETE("/kbs/:kbId", kh.delete)
	if documents != nil {
		documentHandler{service: documents, parsers: parser.NewRegistry()}.register(authenticated)
	}
	if routes != nil {
		chatHandler{service: routes.Chat}.register(authenticated)
		memoryHandler{service: routes.Memory}.register(authenticated)
		traceHandler{service: routes.Trace}.register(authenticated)
		if routes.MCPRepo != nil && routes.MCPServer != nil {
			RegisterMCPRoutes(router, authenticated, routes.MCPRepo, routes.MCPServer)
		}
		if routes.Eval != nil {
			RegisterEvalRoutes(authenticated, routes.Eval)
		}
		if routes.Benchmark != nil {
			RegisterBenchmarkRoute(authenticated, routes.Benchmark)
		}
		if routes.Sandbox != nil && routes.Chats != nil {
			RegisterSandboxRoutes(authenticated, routes.Sandbox, routes.Chats)
		}
		if routes.Wiki != nil {
			RegisterWikiRoutes(authenticated, routes.Wiki)
		}
		if routes.Collab != nil && routes.Chats != nil {
			RegisterCollabRoutes(authenticated, routes.Collab, routes.Chats)
		}
	}
	return router
}

func bindJSON(c *gin.Context, input any) bool {
	if err := c.ShouldBindJSON(input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求体 JSON 无效"})
		return false
	}
	return true
}

func respond(c *gin.Context, status int, data any, err error) {
	if err == nil {
		c.JSON(status, gin.H{"data": data})
		return
	}

	switch {
	case errors.Is(err, service.ErrEmptyCredentials):
		status = http.StatusBadRequest
	case errors.Is(err, service.ErrInvalidCredentials):
		status = http.StatusUnauthorized
	case errors.Is(err, service.ErrUsernameTaken):
		status = http.StatusConflict
	case errors.Is(err, service.ErrDocumentConflict), errors.Is(err, hitl.ErrApprovalResolved):
		status = http.StatusConflict
	case errors.Is(err, service.ErrNotFound), errors.Is(err, pgx.ErrNoRows), errors.Is(err, hitl.ErrApprovalNotFound):
		status = http.StatusNotFound
	case errors.Is(err, memory.ErrInvalidMemory):
		status = http.StatusBadRequest
	case errors.Is(err, service.ErrForbidden):
		status = http.StatusForbidden
	default:
		slog.Error("处理请求失败", "method", c.Request.Method, "route", c.FullPath(), "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "服务器内部错误"})
		return
	}
	c.JSON(status, gin.H{"error": err.Error()})
}
