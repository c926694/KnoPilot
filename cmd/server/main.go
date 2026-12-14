package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/chenpeng/knopilot/internal/agent"
	"github.com/chenpeng/knopilot/internal/agent/collaboration"
	"github.com/chenpeng/knopilot/internal/agent/compaction"
	"github.com/chenpeng/knopilot/internal/agent/hitl"
	"github.com/chenpeng/knopilot/internal/agent/tools"
	"github.com/chenpeng/knopilot/internal/config"
	"github.com/chenpeng/knopilot/internal/eval"
	"github.com/chenpeng/knopilot/internal/handler"
	"github.com/chenpeng/knopilot/internal/llm"
	"github.com/chenpeng/knopilot/internal/mcpserver"
	"github.com/chenpeng/knopilot/internal/memory"
	"github.com/chenpeng/knopilot/internal/parser"
	"github.com/chenpeng/knopilot/internal/pkg/auth"
	"github.com/chenpeng/knopilot/internal/pkg/db"
	"github.com/chenpeng/knopilot/internal/pkg/redis"
	"github.com/chenpeng/knopilot/internal/pkg/storage"
	"github.com/chenpeng/knopilot/internal/repository"
	"github.com/chenpeng/knopilot/internal/retrieval"
	"github.com/chenpeng/knopilot/internal/sandbox"
	"github.com/chenpeng/knopilot/internal/service"
	"github.com/chenpeng/knopilot/internal/trace"
	"github.com/chenpeng/knopilot/internal/wiki"
	"github.com/chenpeng/knopilot/internal/worker"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		slog.Error("服务器退出", "error", err)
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

	jwt := auth.NewJWT(cfg.JWTSecret, 24*time.Hour)
	tenants := repository.NewTenantRepository(pool)
	providers := llm.NewProviderResolver(tenants, cfg.EmbeddingDim)
	accounts := service.NewAuthService(pool, jwt, providers)
	if err := accounts.SeedDefaultAdmin(startup); err != nil {
		return fmt.Errorf("初始化默认管理员: %w", err)
	}
	cancel()

	kbs := repository.NewKnowledgeBaseRepository(pool)
	documents := repository.NewDocumentRepository(pool)
	chunks := repository.NewChunkRepository(pool)
	queue := worker.NewIngestQueue(cache)
	ingest := worker.NewIngestWorker(queue, documents, kbs, objects, parser.NewRegistry(), providers)
	engine := retrieval.NewEngine(chunks, documents, kbs, providers)
	knowledge := service.NewKnowledgeBaseService(kbs, objects)
	documentService := service.NewDocumentService(documents, chunks, kbs, objects, queue, providers, engine)
	chats := repository.NewChatRepository(pool)
	approvals := repository.NewApprovalRepository(pool)
	broker := hitl.NewBroker(approvals, cache)
	if err := broker.Listen(ctx); err != nil {
		return fmt.Errorf("启动审批通知订阅: %w", err)
	}
	memories := memory.NewService(repository.NewMemoryRepository(pool), providers)
	extraction := memory.NewWorker(cache, chats, memories)
	sandboxMgr := sandbox.NewManager("", repository.NewSandboxRepository(pool))
	wikiSvc := wiki.NewService(repository.NewWikiRepository(pool), kbs, documents, repository.NewUserRepository(pool))
	collabRt := collaboration.NewRuntime(repository.NewCollabRepository(pool))
	runtime := agent.NewEngine(tools.Dependencies{Search: engine, Documents: documents, Chunks: chunks, Objects: objects,
		Editor: documentService, Memory: memories, Web: tools.NewWebSearch(tenants),
		Sandbox: sandboxMgr, Wiki: wikiSvc, Collab: collabRt}, broker, compaction.Settings{})
	chat := service.NewChatService(chats, kbs, providers, runtime, approvals, broker, memories, extraction)
	mcpRepo := repository.NewMCPEndpointRepository(pool)
	mcpSrv := mcpserver.NewServer(mcpRepo, kbs, documents, chunks, engine, cache)
	evalSvc := eval.NewService(repository.NewEvalRepository(pool), kbs, engine)
	benchmarkSvc := eval.NewBenchmarkService(knowledge, documentService, evalSvc, documents)
	server := &http.Server{
		Addr: net.JoinHostPort("", strconv.Itoa(cfg.ServerPort)),
		Handler: handler.NewRouterWithAgent(pool, cache, jwt, accounts, knowledge, documentService, handler.AgentRoutes{
			Chat: chat, Chats: chats, Memory: memories, Trace: trace.NewService(repository.NewTraceRepository(pool)),
			MCPRepo: mcpRepo, MCPServer: mcpSrv, Eval: evalSvc, Benchmark: benchmarkSvc,
			Sandbox: sandboxMgr, Wiki: wikiSvc, Collab: collabRt,
		}),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	listener, err := net.Listen("tcp", server.Addr)
	if err != nil {
		return err
	}
	workerContext, stopWorker := context.WithCancel(context.WithoutCancel(ctx))
	var background sync.WaitGroup
	background.Go(func() {
		ingest.Run(workerContext, worker.DefaultConcurrency)
	})
	background.Go(func() { extraction.Run(workerContext) })
	defer func() {
		stopWorker()
		background.Wait()
	}()
	slog.Info("HTTP 服务已启动", "addr", listener.Addr().String())
	done := make(chan error, 1)
	go func() {
		done <- server.Serve(listener)
	}()

	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		shutdownErr := server.Shutdown(shutdown)
		if shutdownErr != nil {
			return errors.Join(shutdownErr, server.Close())
		}
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}
}
