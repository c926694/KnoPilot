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
	"syscall"
	"time"

	"github.com/chenpeng/knopilot/internal/config"
	"github.com/chenpeng/knopilot/internal/handler"
	"github.com/chenpeng/knopilot/internal/pkg/auth"
	"github.com/chenpeng/knopilot/internal/pkg/db"
	"github.com/chenpeng/knopilot/internal/pkg/redis"
	"github.com/chenpeng/knopilot/internal/pkg/storage"
	"github.com/chenpeng/knopilot/internal/repository"
	"github.com/chenpeng/knopilot/internal/service"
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
	accounts := service.NewAuthService(pool, jwt)
	if err := accounts.SeedDefaultAdmin(startup); err != nil {
		return fmt.Errorf("初始化默认管理员: %w", err)
	}
	cancel()

	knowledge := service.NewKnowledgeBaseService(repository.NewKnowledgeBaseRepository(pool), objects)
	server := &http.Server{
		Addr:              net.JoinHostPort("", strconv.Itoa(cfg.ServerPort)),
		Handler:           handler.NewRouter(pool, cache, jwt, accounts, knowledge),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	listener, err := net.Listen("tcp", server.Addr)
	if err != nil {
		return err
	}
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
