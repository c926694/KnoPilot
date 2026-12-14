package handler

import (
	"context"
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/chenpeng/knopilot/internal/repository"
	"github.com/chenpeng/knopilot/internal/sandbox"
)

func RegisterSandboxRoutes(authenticated *gin.RouterGroup, mgr *sandbox.Manager, chats *repository.ChatRepository) {
	// 每条路由使用数据库确认的会话身份。
	routes := authenticated.Group("/sessions/:sessionId/sandbox", func(c *gin.Context) {
		session, err := chats.Get(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"), c.Param("sessionId"))
		if err != nil {
			c.Abort()
			respond(c, http.StatusNotFound, nil, err)
			return
		}
		c.Set("sandbox_scope", sandbox.Scope{TenantID: session.TenantID, UserID: session.UserID, SessionID: session.ID})
	})
	scope := func(c *gin.Context) sandbox.Scope { return c.MustGet("sandbox_scope").(sandbox.Scope) }
	routes.GET("/files", func(c *gin.Context) {
		files, err := mgr.ListFiles(c.Request.Context(), scope(c), c.DefaultQuery("path", "."))
		sandboxResponse(c, files, err)
	})
	routes.GET("/files/content", func(c *gin.Context) {
		path := c.Query("path")
		if path == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "需要文件路径"})
			return
		}
		content, err := mgr.ReadFile(c.Request.Context(), scope(c), path)
		sandboxResponse(c, gin.H{"path": path, "content": content}, err)
	})
	routes.POST("/exec", func(c *gin.Context) {
		var input struct {
			Command    string `json:"command"`
			WorkDir    string `json:"work_dir"`
			TimeoutSec *int   `json:"timeout_sec" binding:"omitempty,min=1,max=120"`
		}
		if !bindJSON(c, &input) {
			return
		}
		var timeout time.Duration
		if input.TimeoutSec != nil {
			timeout = time.Duration(*input.TimeoutSec) * time.Second
		}
		result, err := mgr.Exec(c.Request.Context(), scope(c), input.Command, input.WorkDir, timeout)
		sandboxResponse(c, result, err)
	})
	routes.GET("/executions", func(c *gin.Context) {
		entries, err := mgr.ListExecutions(c.Request.Context(), scope(c), 100)
		respond(c, http.StatusOK, entries, err)
	})
	routes.DELETE("", func(c *gin.Context) {
		err := mgr.Reset(c.Request.Context(), scope(c))
		respond(c, http.StatusOK, gin.H{"deleted": true}, err)
	})
}
func sandboxResponse(c *gin.Context, data any, err error) {
	switch {
	case errors.Is(err, sandbox.ErrBlocked), errors.Is(err, sandbox.ErrTooLarge):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
	case errors.Is(err, os.ErrNotExist):
		c.JSON(http.StatusNotFound, gin.H{"error": "文件或目录不存在"})
	case errors.Is(err, context.DeadlineExceeded):
		c.JSON(http.StatusRequestTimeout, gin.H{"error": "执行超时", "data": data})
	default:
		respond(c, http.StatusOK, data, err)
	}
}
