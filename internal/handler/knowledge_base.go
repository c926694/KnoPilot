package handler

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/chenpeng/knopilot/internal/model"
	"github.com/chenpeng/knopilot/internal/service"
)

type knowledgeBaseHandler struct {
	service *service.KnowledgeBaseService
}

func (h knowledgeBaseHandler) create(c *gin.Context) {
	settings := model.DefaultKnowledgeBaseSettings()
	if !bindKnowledgeBaseSettings(c, &settings) {
		return
	}
	kb, err := h.service.Create(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"), settings)
	respond(c, http.StatusCreated, kb, err)
}

func (h knowledgeBaseHandler) list(c *gin.Context) {
	kbs, err := h.service.List(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"))
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": kbs, "total": len(kbs)})
}

func (h knowledgeBaseHandler) get(c *gin.Context) {
	kb, err := h.service.Get(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"), c.Param("kbId"))
	respond(c, http.StatusOK, kb, err)
}

func (h knowledgeBaseHandler) update(c *gin.Context) {
	tenantID, userID, kbID := c.GetString("tenant_id"), c.GetString("user_id"), c.Param("kbId")
	existing, err := h.service.Get(c.Request.Context(), tenantID, userID, kbID)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	if existing.OwnerUserID != userID {
		respond(c, http.StatusOK, nil, service.ErrForbidden)
		return
	}

	settings := existing.KnowledgeBaseSettings
	if !bindKnowledgeBaseSettings(c, &settings) {
		return
	}
	kb, err := h.service.Update(c.Request.Context(), tenantID, userID, kbID, settings)
	respond(c, http.StatusOK, kb, err)
}

func (h knowledgeBaseHandler) delete(c *gin.Context) {
	err := h.service.Delete(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"), c.Param("kbId"))
	respond(c, http.StatusOK, nil, err)
}

func bindKnowledgeBaseSettings(c *gin.Context, settings *model.KnowledgeBaseSettings) bool {
	input := settings
	if !bindJSON(c, &input) {
		return false
	}

	var message string
	switch {
	case input == nil:
		message = "知识库配置必须是 JSON 对象"
	case strings.TrimSpace(settings.Name) == "":
		message = "知识库名称不能为空"
	case settings.Visibility != model.VisibilityTenant && settings.Visibility != model.VisibilityPrivate:
		message = "知识库可见范围必须为 tenant 或 private"
	case settings.ChunkSize <= 0 || settings.ParentChunkSize < settings.ChunkSize:
		message = "分片大小必须为正数，父分片大小必须大于或等于子分片大小"
	case settings.ChunkOverlap < 0 || settings.ChunkOverlap >= settings.ChunkSize:
		message = "重叠长度必须大于或等于零且小于子分片大小"
	case settings.VectorWeight < 0 || settings.KeywordWeight < 0:
		message = "检索权重必须大于或等于零"
	case settings.RerankTopK <= 0:
		message = "重排结果数量必须为正整数"
	}
	if message != "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": message})
		return false
	}
	return true
}
