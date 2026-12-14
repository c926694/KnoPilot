package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/chenpeng/knopilot/internal/config"
	"github.com/chenpeng/knopilot/internal/llm"
	"github.com/chenpeng/knopilot/internal/memory"
	"github.com/chenpeng/knopilot/internal/parser"
	"github.com/chenpeng/knopilot/internal/pkg/db"
	"github.com/chenpeng/knopilot/internal/pkg/redis"
	"github.com/chenpeng/knopilot/internal/pkg/storage"
	"github.com/chenpeng/knopilot/internal/repository"
	"github.com/chenpeng/knopilot/internal/worker"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		slog.Error("入库 Worker 退出", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	startup, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	pool, err := db.Open(startup, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	cache, err := redis.Open(startup, cfg.RedisAddr)
	if err != nil {
		return err
	}
	defer cache.Close()
	objects, err := storage.Open(startup, cfg.MinIOEndpoint, cfg.MinIOAccessKey, cfg.MinIOSecretKey, cfg.MinIOBucket)
	if err != nil {
		return err
	}
	cancel()
	providers := llm.NewProviderResolver(repository.NewTenantRepository(pool), cfg.EmbeddingDim)
	ingest := worker.NewIngestWorker(worker.NewIngestQueue(cache), repository.NewDocumentRepository(pool),
		repository.NewKnowledgeBaseRepository(pool), objects, parser.NewRegistry(), providers)
	extraction := memory.NewWorker(cache, repository.NewChatRepository(pool),
		memory.NewService(repository.NewMemoryRepository(pool), providers))
	slog.Info("入库 Worker 已启动", "concurrency", worker.DefaultConcurrency)
	var background sync.WaitGroup
	background.Go(func() { ingest.Run(ctx, worker.DefaultConcurrency) })
	background.Go(func() { extraction.Run(ctx) })
	background.Wait()
	return nil
}
