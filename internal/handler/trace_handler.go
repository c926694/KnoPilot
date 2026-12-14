package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/chenpeng/knopilot/internal/trace"
)

type traceHandler struct{ service *trace.Service }

func (h traceHandler) register(api *gin.RouterGroup) {
	api.GET("/traces", h.list)
	api.GET("/traces/:traceId", h.get)
}

func (h traceHandler) list(c *gin.Context) {
	result, err := h.service.List(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"), c.Query("session_id"))
	respond(c, http.StatusOK, result, err)
}

func (h traceHandler) get(c *gin.Context) {
	result, err := h.service.Get(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"), c.Param("traceId"))
	respond(c, http.StatusOK, result, err)
}
