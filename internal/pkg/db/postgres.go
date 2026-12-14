package db

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	pgxvector "github.com/pgvector/pgvector-go/pgx"

	"github.com/chenpeng/knopilot/migrations"
)

func Open(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("加载 PostgreSQL 配置: %w", err)
	}

	if err := Migrate(ctx, databaseURL); err != nil {
		return nil, err
	}

	cfg.AfterConnect = pgxvector.RegisterTypes
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("连接 PostgreSQL: %w", err)
	}
	return pool, nil
}

func Migrate(ctx context.Context, databaseURL string) error {
	// 新数据库需要先创建 vector 扩展，再由连接池注册向量类型。
	conn, err := pgx.Connect(ctx, databaseURL)
	if err != nil {
		return fmt.Errorf("连接迁移数据库: %w", err)
	}
	defer conn.Close(context.Background())

	if _, err := conn.Exec(ctx, migrations.Initial, pgx.QueryExecModeSimpleProtocol); err != nil {
		return fmt.Errorf("执行 001_init.sql: %w", err)
	}
	if _, err := conn.Exec(ctx, migrations.Extensions, pgx.QueryExecModeSimpleProtocol); err != nil {
		return fmt.Errorf("执行 002_extensions.sql: %w", err)
	}
	return nil
}
