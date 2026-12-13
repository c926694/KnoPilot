package redis

import (
	"context"
	"fmt"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

type Client struct {
	*goredis.Client
}

func Open(ctx context.Context, addr string) (*Client, error) {
	client := goredis.NewClient(&goredis.Options{Addr: addr})
	if err := client.Ping(ctx).Err(); err != nil {
		client.Close()
		return nil, fmt.Errorf("连接 Redis: %w", err)
	}
	return &Client{client}, nil
}

func (c *Client) Allow(ctx context.Context, key string, limit int64, window time.Duration) (bool, time.Duration, error) {
	now := time.Now()
	start := now.Truncate(window)
	remaining := start.Add(window).Sub(now)
	redisKey := fmt.Sprintf("knopilot:limit:%s:%d", key, start.UnixNano())

	// 计数与过期时间一起写入，后续请求沿用该时间窗口。
	pipeline := c.TxPipeline()
	count := pipeline.Incr(ctx, redisKey)
	pipeline.PExpireAt(ctx, redisKey, start.Add(window))
	if _, err := pipeline.Exec(ctx); err != nil {
		return false, 0, err
	}
	return count.Val() <= limit, remaining, nil
}

func (c *Client) Push(ctx context.Context, queue, value string) error {
	return c.RPush(ctx, "knopilot:queue:"+queue, value).Err()
}

func (c *Client) BlockingPop(ctx context.Context, queue string, timeout time.Duration) (string, error) {
	result, err := c.BLPop(ctx, timeout, "knopilot:queue:"+queue).Result()
	if err != nil {
		return "", err
	}
	return result[1], nil
}
