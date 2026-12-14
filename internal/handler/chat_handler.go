package handler

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/chenpeng/knopilot/internal/event"
	"github.com/chenpeng/knopilot/internal/service"
)

type chatHandler struct{ service *service.ChatService }

func (h chatHandler) register(api *gin.RouterGroup) {
	api.POST("/sessions", h.create)
	api.GET("/sessions", h.list)
	api.GET("/sessions/:sessionId", h.get)
	api.PUT("/sessions/:sessionId", h.update)
	api.DELETE("/sessions/:sessionId", h.remove)
	api.POST("/sessions/:sessionId/chat/stream", h.stream)
	api.GET("/agent/approvals", h.approvals)
	api.POST("/agent/approvals/:approvalId/resolve", h.resolve)
	api.POST("/sessions/:sessionId/extract-memories", h.extract)
}

func (h chatHandler) create(c *gin.Context) {
	var input struct {
		Title string   `json:"title"`
		KBIDs []string `json:"kb_ids"`
	}
	if !bindJSON(c, &input) {
		return
	}
	result, err := h.service.Create(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"), strings.TrimSpace(input.Title), input.KBIDs)
	respond(c, http.StatusCreated, result, err)
}

func (h chatHandler) list(c *gin.Context) {
	result, err := h.service.List(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"))
	respond(c, http.StatusOK, result, err)
}

func (h chatHandler) get(c *gin.Context) {
	result, err := h.service.Get(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"), c.Param("sessionId"))
	respond(c, http.StatusOK, result, err)
}

func (h chatHandler) update(c *gin.Context) {
	var input struct {
		Title *string   `json:"title"`
		KBIDs *[]string `json:"kb_ids"`
	}
	if !bindJSON(c, &input) {
		return
	}
	if input.Title != nil {
		*input.Title = strings.TrimSpace(*input.Title)
		if *input.Title == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "标题不能为空"})
			return
		}
	}
	result, err := h.service.Update(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"), c.Param("sessionId"), input.Title, input.KBIDs)
	respond(c, http.StatusOK, result, err)
}

func (h chatHandler) remove(c *gin.Context) {
	err := h.service.Delete(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"), c.Param("sessionId"))
	respond(c, http.StatusOK, gin.H{"deleted": true}, err)
}

func (h chatHandler) stream(c *gin.Context) {
	var input service.ChatInput
	if !bindJSON(c, &input) {
		return
	}
	input.Query = strings.TrimSpace(input.Query)
	if input.Query == "" || input.MaxSteps < 0 || input.MaxSteps > 32 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "需要问题内容，max_steps 须在 1 至 32 之间"})
		return
	}
	ctx, cancel := context.WithCancel(c.Request.Context())
	defer cancel()
	turn, err := h.service.Prepare(ctx, c.GetString("tenant_id"), c.GetString("user_id"), c.Param("sessionId"), input)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	bus := event.NewEventBus(32)
	subscription := bus.Subscribe()
	defer subscription.Cancel()
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache, no-transform")
	c.Header("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)
	c.Writer.Flush()
	go func() {
		defer bus.Close()
		if err := h.service.Stream(ctx, turn, bus); err != nil && ctx.Err() == nil {
			slog.ErrorContext(ctx, "处理对话事件流失败", "error", err)
			_ = bus.Emit(ctx, event.Error, gin.H{"message": "本轮对话执行失败，请查看追踪记录。"})
		}
	}()
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case value, ok := <-subscription.Events:
			if !ok {
				return
			}
			c.SSEvent(value.Type, value.Data)
			c.Writer.Flush()
		case <-heartbeat.C:
			if _, err := fmt.Fprint(c.Writer, ": heartbeat\n\n"); err != nil {
				return
			}
			c.Writer.Flush()
		}
	}
}

func (h chatHandler) approvals(c *gin.Context) {
	result, err := h.service.ListApprovals(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"), c.Query("status"))
	respond(c, http.StatusOK, result, err)
}

func (h chatHandler) resolve(c *gin.Context) {
	var input struct {
		Approved *bool  `json:"approved" binding:"required"`
		Note     string `json:"note"`
	}
	if !bindJSON(c, &input) {
		return
	}
	result, err := h.service.ResolveApproval(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"),
		c.Param("approvalId"), *input.Approved, input.Note)
	respond(c, http.StatusOK, result, err)
}

func (h chatHandler) extract(c *gin.Context) {
	err := h.service.ExtractMemories(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"), c.Param("sessionId"))
	respond(c, http.StatusAccepted, gin.H{"queued": true}, err)
}
