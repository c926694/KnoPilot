package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"

	"github.com/joho/godotenv"
)

type Config struct {
	ServerPort      int
	DatabaseURL     string
	RedisAddr       string
	MinIOEndpoint   string
	MinIOAccessKey  string
	MinIOSecretKey  string
	MinIOBucket     string
	JWTSecret       string
	EmbeddingDim    int
	OpenAIAPIKey    string
	OpenAIBaseURL   string
	OpenAIChatModel string
	EmbeddingAPIURL string
	RerankAPIURL    string
	VLMAPIURL       string
	WebSearchAPIKey string
}

func Load() (Config, error) {
	if err := godotenv.Load(); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Config{}, fmt.Errorf("读取 .env: %w", err)
	}

	port, err := strconv.Atoi(env("SERVER_PORT", "28080"))
	if err != nil || port < 1 || port > 65535 {
		return Config{}, errors.New("SERVER_PORT 必须是 1 至 65535 的整数")
	}

	embeddingDim, err := strconv.Atoi(env("EMBEDDING_DIM", "384"))
	if err != nil || embeddingDim <= 0 {
		return Config{}, errors.New("EMBEDDING_DIM 必须是正整数")
	}

	jwtSecret := env("JWT_SECRET", "knopilot-local-development-secret")
	if jwtSecret == "" {
		return Config{}, errors.New("JWT_SECRET 不能为空")
	}

	return Config{
		ServerPort:      port,
		DatabaseURL:     env("DATABASE_URL", "postgres://knopilot:knopilot@127.0.0.1:28432/knopilot?sslmode=disable"),
		RedisAddr:       env("REDIS_ADDR", "127.0.0.1:28379"),
		MinIOEndpoint:   env("MINIO_ENDPOINT", "127.0.0.1:28900"),
		MinIOAccessKey:  env("MINIO_ACCESS_KEY", "minioadmin"),
		MinIOSecretKey:  env("MINIO_SECRET_KEY", "minioadmin"),
		MinIOBucket:     env("MINIO_BUCKET", "knopilot-docs"),
		JWTSecret:       jwtSecret,
		EmbeddingDim:    embeddingDim,
		OpenAIAPIKey:    os.Getenv("OPENAI_API_KEY"),
		OpenAIBaseURL:   os.Getenv("OPENAI_BASE_URL"),
		OpenAIChatModel: os.Getenv("OPENAI_CHAT_MODEL"),
		EmbeddingAPIURL: os.Getenv("EMBEDDING_API_URL"),
		RerankAPIURL:    os.Getenv("RERANK_API_URL"),
		VLMAPIURL:       os.Getenv("VLM_API_URL"),
		WebSearchAPIKey: os.Getenv("WEB_SEARCH_API_KEY"),
	}, nil
}

func env(key, defaultValue string) string {
	if value, ok := os.LookupEnv(key); ok {
		return value
	}
	return defaultValue
}
