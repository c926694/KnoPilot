package handler

import (
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/chenpeng/knopilot/internal/agent/collaboration"
	"github.com/chenpeng/knopilot/internal/eval"
	"github.com/chenpeng/knopilot/internal/repository"
	"github.com/gin-gonic/gin"
)

func RegisterCollabRoutes(authenticated *gin.RouterGroup, rt *collaboration.Runtime, chats *repository.ChatRepository) {
	agents := authenticated.Group("/sessions/:sessionId/agents", func(c *gin.Context) {
		_, err := chats.Get(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"), c.Param("sessionId"))
		if err != nil {
			c.Abort()
			respond(c, http.StatusOK, nil, err)
			return
		}
		c.Next()
	})
	agents.GET("", func(c *gin.Context) {
		state, err := rt.Session(c.Request.Context(), c.GetString("tenant_id"), c.Param("sessionId"))
		respond(c, http.StatusOK, state, err)
	})
	agents.POST("/:runId/interrupt", func(c *gin.Context) {
		run, err := rt.Interrupt(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"), c.Param("sessionId"), c.Param("runId"))
		if errors.Is(err, collaboration.ErrInactive) {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		respond(c, http.StatusOK, run, err)
	})
}

func RegisterBenchmarkRoute(authenticated *gin.RouterGroup, svc *eval.BenchmarkService) {
	authenticated.POST("/eval/datasets/seed-benchmark", func(c *gin.Context) {
		var input struct {
			KBID string `json:"kb_id"`
		}
		if err := c.ShouldBindJSON(&input); err != nil && !errors.Is(err, io.EOF) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请求体需要使用 JSON 格式"})
			return
		}
		result, err := svc.Seed(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"), strings.TrimSpace(input.KBID))
		respond(c, http.StatusCreated, result, err)
	})
}
