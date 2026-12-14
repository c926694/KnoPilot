package handler

import (
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/chenpeng/knopilot/internal/eval"
	"github.com/chenpeng/knopilot/internal/model"
	"github.com/gin-gonic/gin"
)

func RegisterEvalRoutes(authenticated *gin.RouterGroup, svc *eval.Service) {
	h := evalHandler{service: svc}
	api := authenticated.Group("/eval")
	api.POST("/datasets", h.createDataset)
	api.GET("/datasets", h.listDatasets)
	api.DELETE("/datasets/:datasetId", h.deleteDataset)
	api.POST("/datasets/:datasetId/run", h.runDataset)
	api.GET("/runs", h.listRuns)
	api.GET("/runs/:runId", h.getRun)
}

type evalHandler struct {
	service *eval.Service
}

type evalDatasetInput struct {
	KBID        string           `json:"kb_id"`
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Cases       []model.EvalCase `json:"cases"`
}

func (h evalHandler) createDataset(c *gin.Context) {
	var input evalDatasetInput
	if !bindJSON(c, &input) {
		return
	}
	input.Name, input.KBID = strings.TrimSpace(input.Name), strings.TrimSpace(input.KBID)
	if input.Name == "" || input.KBID == "" || len(input.Cases) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "需要提供评测集名称、知识库 ID 和至少一条评测用例"})
		return
	}
	knownIDs := make(map[string]bool, len(input.Cases))
	for i := range input.Cases {
		item := &input.Cases[i]
		item.Query = strings.TrimSpace(item.Query)
		if item.Query == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "评测用例的 query 不能为空"})
			return
		}
		if item.ID != "" {
			if knownIDs[item.ID] {
				c.JSON(http.StatusBadRequest, gin.H{"error": "评测用例 ID 不能重复"})
				return
			}
			knownIDs[item.ID] = true
		}
	}
	dataset, err := h.service.CreateDataset(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"),
		model.EvalDataset{KBID: input.KBID, Name: input.Name, Description: input.Description, Cases: input.Cases})
	respond(c, http.StatusCreated, dataset, err)
}

func (h evalHandler) listDatasets(c *gin.Context) {
	datasets, err := h.service.ListDatasets(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"))
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": datasets, "total": len(datasets)})
}

func (h evalHandler) deleteDataset(c *gin.Context) {
	err := h.service.DeleteDataset(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"), c.Param("datasetId"))
	if err != nil {
		respond(c, http.StatusNoContent, nil, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h evalHandler) runDataset(c *gin.Context) {
	var input struct {
		TopK *int `json:"top_k"`
	}
	if err := c.ShouldBindJSON(&input); err != nil && !errors.Is(err, io.EOF) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求体 JSON 无效"})
		return
	}
	topK := 5
	if input.TopK != nil {
		topK = *input.TopK
	}
	if topK < 1 || topK > 100 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "top_k 必须介于 1 和 100 之间"})
		return
	}
	run, err := h.service.RunDataset(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"), c.Param("datasetId"), topK)
	respond(c, http.StatusOK, run, err)
}

func (h evalHandler) listRuns(c *gin.Context) {
	runs, err := h.service.ListRuns(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"))
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": runs, "total": len(runs)})
}

func (h evalHandler) getRun(c *gin.Context) {
	run, err := h.service.GetRun(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"), c.Param("runId"))
	respond(c, http.StatusOK, run, err)
}
