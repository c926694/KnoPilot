package handler

import (
	"io"
	"net/http"
	"path"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/chenpeng/knopilot/internal/parser"
	"github.com/chenpeng/knopilot/internal/pkg/textutil"
	"github.com/chenpeng/knopilot/internal/retrieval"
	"github.com/chenpeng/knopilot/internal/service"
	"github.com/chenpeng/knopilot/internal/worker"
)

type documentHandler struct {
	service *service.DocumentService
	parsers *parser.Registry
}

func (h documentHandler) register(api *gin.RouterGroup) {
	api.POST("/kbs/:kbId/documents/upload", h.upload)
	api.GET("/kbs/:kbId/documents", h.list)
	api.GET("/documents/:docId", h.get)
	api.POST("/documents/:docId/retry", h.retry)
	api.DELETE("/documents/:docId", h.delete)
	api.GET("/documents/:docId/chunks", h.chunks)
	api.PUT("/chunks/:chunkId", h.updateChunk)
	api.POST("/kbs/:kbId/search", h.search)
}

func (h documentHandler) upload(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, worker.MaxDocumentBytes+(1<<20))
	reader, err := c.Request.MultipartReader()
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请上传 multipart/form-data 格式的文件"})
		return
	}
	overwrite := c.Query("overwrite")
	var input service.UploadDocument
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "上传请求格式或大小无效"})
			return
		}
		switch part.FormName() {
		case "file":
			input.Filename = path.Base(strings.ReplaceAll(part.FileName(), "\\", "/"))
			if len(input.Filename) > 255 || !h.parsers.Supports(input.Filename) {
				c.JSON(http.StatusBadRequest, gin.H{"error": "文件名称无效或文档格式不受支持"})
				return
			}
			input.Content, err = io.ReadAll(io.LimitReader(part, worker.MaxDocumentBytes+1))
			if err != nil || len(input.Content) > worker.MaxDocumentBytes {
				c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "上传文件不得超过 32 MiB"})
				return
			}
			input.MIMEType = part.Header.Get("Content-Type")
			if input.MIMEType == "" {
				input.MIMEType = http.DetectContentType(input.Content)
			}
		case "overwrite":
			value, err := io.ReadAll(io.LimitReader(part, 16))
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": "overwrite 参数无效"})
				return
			}
			overwrite = string(value)
		}
	}
	if len(input.Content) == 0 || overwrite != "" && overwrite != "true" && overwrite != "false" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "文件不能为空，overwrite 仅支持 true 或 false"})
		return
	}
	input.Overwrite = overwrite == "true"

	result, err := h.service.Upload(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"), c.Param("kbId"), input)
	status := http.StatusAccepted
	if result.Deduplicated {
		status = http.StatusOK
	}
	respond(c, status, result, err)
}

func (h documentHandler) list(c *gin.Context) {
	data, err := h.service.List(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"), c.Param("kbId"))
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": data, "total": len(data)})
}

func (h documentHandler) get(c *gin.Context) {
	doc, err := h.service.Get(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"), c.Param("docId"))
	respond(c, http.StatusOK, doc, err)
}

func (h documentHandler) retry(c *gin.Context) {
	doc, err := h.service.Retry(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"), c.Param("docId"))
	respond(c, http.StatusAccepted, doc, err)
}

func (h documentHandler) delete(c *gin.Context) {
	err := h.service.Delete(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"), c.Param("docId"))
	respond(c, http.StatusOK, nil, err)
}

func (h documentHandler) chunks(c *gin.Context) {
	chunkType := c.DefaultQuery("chunk_type", "all")
	if chunkType != "all" && chunkType != "parent" && chunkType != "child" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "chunk_type 必须为 all、parent 或 child"})
		return
	}
	data, err := h.service.ListChunks(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"), c.Param("docId"), chunkType)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": data, "total": len(data)})
}

func (h documentHandler) updateChunk(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, worker.MaxDocumentBytes)
	var input struct {
		Content string `json:"content"`
	}
	if !bindJSON(c, &input) {
		return
	}
	input.Content = textutil.Normalize(input.Content)
	if input.Content == "" || strings.IndexByte(input.Content, 0) >= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "分片正文不能为空或包含空字符"})
		return
	}
	chunk, err := h.service.UpdateChunk(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"), c.Param("chunkId"), input.Content)
	respond(c, http.StatusOK, chunk, err)
}

func (h documentHandler) search(c *gin.Context) {
	input := retrieval.SearchRequest{Mode: retrieval.Hybrid}
	if !bindJSON(c, &input) {
		return
	}
	input.Query = strings.TrimSpace(input.Query)
	switch {
	case input.Query == "":
		c.JSON(http.StatusBadRequest, gin.H{"error": "query 不能为空"})
	case input.Mode != retrieval.Hybrid && input.Mode != retrieval.Semantic && input.Mode != retrieval.Keyword:
		c.JSON(http.StatusBadRequest, gin.H{"error": "mode 必须为 hybrid、semantic 或 keyword"})
	case input.TopK < 0 || input.TopK > 100:
		c.JSON(http.StatusBadRequest, gin.H{"error": "top_k 必须为 0 至 100 的整数"})
	default:
		result, err := h.service.Search(c.Request.Context(), c.GetString("tenant_id"), c.GetString("user_id"), c.Param("kbId"), input)
		respond(c, http.StatusOK, result, err)
	}
}
