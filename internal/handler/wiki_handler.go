package handler

import (
	"errors"
	"net/http"

	"github.com/chenpeng/knopilot/internal/repository"
	"github.com/chenpeng/knopilot/internal/wiki"
	"github.com/gin-gonic/gin"
)

func wikiScope(c *gin.Context) wiki.Scope {
	return wiki.Scope{TenantID: c.GetString("tenant_id"), UserID: c.GetString("user_id"), KBID: c.Param("kbId")}
}
func wikiRespond(c *gin.Context, status int, value any, err error) {
	switch {
	case errors.Is(err, wiki.ErrVersionConflict), errors.Is(err, repository.ErrSlugConflict):
		status = http.StatusConflict
	case errors.Is(err, wiki.ErrInvalid):
		status = http.StatusBadRequest
	case errors.Is(err, wiki.ErrForbidden):
		status = http.StatusForbidden
	default:
		respond(c, status, value, err)
		return
	}
	c.JSON(status, gin.H{"error": err.Error()})
}
func wikiBody[T any](status int, fn func(*gin.Context, wiki.Scope, T) (any, error)) gin.HandlerFunc {
	return func(c *gin.Context) {
		var body T
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		value, err := fn(c, wikiScope(c), body)
		wikiRespond(c, status, value, err)
	}
}

type rollbackInput struct {
	Version         int `json:"version" binding:"required,min=1"`
	ExpectedVersion int `json:"expected_version" binding:"min=0"`
}
type resolutionInput struct {
	Status string `json:"status" binding:"omitempty,oneof=resolved"`
	Note   string `json:"resolution_note"`
}

func RegisterWikiRoutes(authenticated *gin.RouterGroup, svc *wiki.Service) {
	g := authenticated.Group("/kbs/:kbId/wiki")
	g.GET("/pages", func(c *gin.Context) {
		var filter repository.WikiPageFilter
		if err := c.ShouldBindQuery(&filter); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		pages, total, err := svc.ListPages(c.Request.Context(), wikiScope(c), filter)
		if err != nil {
			wikiRespond(c, http.StatusOK, nil, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": pages, "total": total})
	})
	g.POST("/pages", wikiBody(http.StatusCreated, func(c *gin.Context, a wiki.Scope, in wiki.PageInput) (any, error) {
		return svc.CreatePage(c.Request.Context(), a, in)
	}))
	g.GET("/pages/:slug", func(c *gin.Context) {
		d, err := svc.GetPageDetail(c.Request.Context(), wikiScope(c), c.Param("slug"))
		wikiRespond(c, http.StatusOK, d, err)
	})
	g.PUT("/pages/:slug", wikiBody(http.StatusOK, func(c *gin.Context, a wiki.Scope, in wiki.PageInput) (any, error) {
		return svc.UpdatePage(c.Request.Context(), a, c.Param("slug"), in)
	}))
	g.DELETE("/pages/:slug", func(c *gin.Context) {
		err := svc.DeletePage(c.Request.Context(), wikiScope(c), c.Param("slug"))
		wikiRespond(c, http.StatusOK, nil, err)
	})
	g.GET("/pages/:slug/revisions", func(c *gin.Context) {
		versions, err := svc.ListRevisions(c.Request.Context(), wikiScope(c), c.Param("slug"))
		wikiRespond(c, http.StatusOK, versions, err)
	})
	g.POST("/pages/:slug/rollback", wikiBody(http.StatusOK, func(c *gin.Context, a wiki.Scope, in rollbackInput) (any, error) {
		return svc.RollbackPage(c.Request.Context(), a, c.Param("slug"), in.Version, in.ExpectedVersion)
	}))
	g.GET("/graph", func(c *gin.Context) {
		graph, err := svc.Graph(c.Request.Context(), wikiScope(c))
		wikiRespond(c, http.StatusOK, graph, err)
	})
	g.POST("/lint", func(c *gin.Context) {
		result, err := svc.Lint(c.Request.Context(), wikiScope(c))
		wikiRespond(c, http.StatusOK, result, err)
	})
	g.GET("/issues", func(c *gin.Context) {
		issues, err := svc.ListIssues(c.Request.Context(), wikiScope(c), c.Query("status"))
		wikiRespond(c, http.StatusOK, issues, err)
	})
	g.POST("/issues", wikiBody(http.StatusCreated, func(c *gin.Context, a wiki.Scope, in wiki.IssueInput) (any, error) {
		return svc.CreateIssue(c.Request.Context(), a, in)
	}))
	g.PUT("/issues/:issueId", wikiBody(http.StatusOK, func(c *gin.Context, a wiki.Scope, in resolutionInput) (any, error) {
		return svc.ResolveIssue(c.Request.Context(), a, c.Param("issueId"), in.Note)
	}))
}
