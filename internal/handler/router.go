package handler

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sync/errgroup"

	"github.com/chenpeng/knopilot/internal/middleware"
	"github.com/chenpeng/knopilot/internal/parser"
	"github.com/chenpeng/knopilot/internal/pkg/auth"
	"github.com/chenpeng/knopilot/internal/pkg/redis"
	"github.com/chenpeng/knopilot/internal/service"
)

func NewRouter(pool *pgxpool.Pool, cache *redis.Client, jwt *auth.JWT, accounts *service.AuthService, knowledge *service.KnowledgeBaseService, documents ...*service.DocumentService) *gin.Engine {
	router := gin.New()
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
	authenticated.POST("/kbs", kh.create)
	authenticated.GET("/kbs", kh.list)
	authenticated.GET("/kbs/:kbId", kh.get)
	authenticated.PUT("/kbs/:kbId", kh.update)
	authenticated.DELETE("/kbs/:kbId", kh.delete)
	if len(documents) > 0 {
		documentHandler{service: documents[0], parsers: parser.NewRegistry()}.register(authenticated)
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
	case errors.Is(err, service.ErrDocumentConflict):
		status = http.StatusConflict
	case errors.Is(err, service.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, service.ErrForbidden):
		status = http.StatusForbidden
	default:
		slog.Error("处理请求失败", "method", c.Request.Method, "route", c.FullPath(), "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "服务器内部错误"})
		return
	}
	c.JSON(status, gin.H{"error": err.Error()})
}
