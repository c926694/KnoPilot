package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/chenpeng/knopilot/internal/model"
	"github.com/chenpeng/knopilot/internal/service"
)

type authHandler struct {
	service *service.AuthService
}

func (h authHandler) register(c *gin.Context) {
	var input service.RegisterInput
	if !bindJSON(c, &input) {
		return
	}
	account, err := h.service.Register(c.Request.Context(), input)
	respond(c, http.StatusCreated, account, err)
}

func (h authHandler) login(c *gin.Context) {
	var input service.LoginInput
	if !bindJSON(c, &input) {
		return
	}
	account, err := h.service.Login(c.Request.Context(), input)
	respond(c, http.StatusOK, account, err)
}

func (h authHandler) me(c *gin.Context) {
	account, err := h.service.GetMe(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"))
	respond(c, http.StatusOK, account, err)
}

func (h authHandler) getTenantSettings(c *gin.Context) {
	settings, err := h.service.GetTenantSettings(c.Request.Context(), c.GetString("tenant_id"))
	respond(c, http.StatusOK, settings, err)
}

func (h authHandler) getTenantRuntimeStatus(c *gin.Context) {
	status, err := h.service.GetTenantRuntimeStatus(c.Request.Context(), c.GetString("tenant_id"))
	respond(c, http.StatusOK, status, err)
}

func (h authHandler) updateTenantSettings(c *gin.Context) {
	var input model.ModelConfig
	if !bindJSON(c, &input) {
		return
	}
	if input == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "模型配置必须是 JSON 对象"})
		return
	}
	settings, err := h.service.UpdateTenantSettings(c.Request.Context(), c.GetString("tenant_id"), c.GetString("role"), input)
	respond(c, http.StatusOK, settings, err)
}
