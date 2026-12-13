package middleware

import (
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/chenpeng/knopilot/internal/pkg/redis"
)

func RateLimit(client *redis.Client, scope string, limit int64, window time.Duration) gin.HandlerFunc {
	return func(c *gin.Context) {
		key := c.ClientIP()
		if userID := c.GetString("user_id"); userID != "" {
			key = c.GetString("tenant_id") + ":" + userID
		}

		allowed, remaining, err := client.Allow(c.Request.Context(), scope+":"+key, limit, window)
		if err != nil {
			slog.Error("读取 Redis 限流计数失败", "error", err)
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "请求计数服务暂不可用"})
			return
		}
		if !allowed {
			retryAfter := (remaining + time.Second - 1) / time.Second
			c.Header("Retry-After", strconv.FormatInt(int64(retryAfter), 10))
			c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{"error": "请求过于频繁"})
			return
		}
		c.Next()
	}
}
