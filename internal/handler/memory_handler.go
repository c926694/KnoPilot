package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/chenpeng/knopilot/internal/memory"
)

type memoryHandler struct{ service *memory.Service }

func (h memoryHandler) register(api *gin.RouterGroup) {
	api.GET("/memories", h.list)
	api.POST("/memories", h.create)
	api.PUT("/memories/:memoryId", h.update)
	api.DELETE("/memories/:memoryId", h.remove)
}

func (h memoryHandler) list(c *gin.Context) {
	category := c.Query("category")
	if category != "" && !memory.ValidCategory(category) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "记忆分类无效"})
		return
	}
	result, err := h.service.List(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"), category, c.Query("query"))
	respond(c, http.StatusOK, result, err)
}

func (h memoryHandler) create(c *gin.Context) {
	var input memory.Input
	if !bindJSON(c, &input) {
		return
	}
	result, err := h.service.Create(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"), "", input)
	respond(c, http.StatusCreated, result, err)
}

func (h memoryHandler) update(c *gin.Context) {
	var input memory.Input
	if !bindJSON(c, &input) {
		return
	}
	result, err := h.service.Update(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"), c.Param("memoryId"), input)
	respond(c, http.StatusOK, result, err)
}

func (h memoryHandler) remove(c *gin.Context) {
	err := h.service.Delete(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"), c.Param("memoryId"))
	respond(c, http.StatusOK, gin.H{"deleted": true}, err)
}
