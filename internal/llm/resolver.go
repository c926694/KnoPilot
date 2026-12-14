package llm

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/chenpeng/knopilot/internal/model"
)

type TenantReader interface {
	Get(context.Context, string) (model.Tenant, error)
}

type Providers struct {
	Chat           ChatProvider
	ChatConfigured bool
	Embedding      EmbeddingProvider
	Rerank         RerankProvider
	VLM            VLMParserProvider
}

type ProviderResolver struct {
	tenants     TenantReader
	client      *http.Client
	environment model.ModelConfig
	dimension   int
}

func NewProviderResolver(tenants TenantReader, embeddingDim int) *ProviderResolver {
	if embeddingDim == 0 {
		embeddingDim = StorageEmbeddingDim
	}
	environment := model.ModelConfig{}
	for _, key := range []string{
		"openai_api_key", "openai_base_url", "openai_chat_model", "embedding_api_key", "embedding_api_url",
		"embedding_model", "rerank_api_key", "rerank_api_url", "rerank_model", "rerank_api_format",
		"vlm_api_key", "vlm_api_url", "vlm_model",
	} {
		environment[key] = strings.TrimSpace(os.Getenv(strings.ToUpper(key)))
	}
	return &ProviderResolver{tenants: tenants, dimension: embeddingDim, environment: environment, client: &http.Client{
		Timeout:       2 * time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (r *ProviderResolver) Resolve(ctx context.Context, tenantID, embeddingModel string) (Providers, error) {
	tenant, err := r.tenants.Get(ctx, tenantID)
	if err != nil {
		return Providers{}, err
	}
	cfg := tenant.ModelConfig
	providers := Providers{
		Chat:      unavailableChat{},
		Embedding: LocalHashEmbedder{Dimension: r.dimension},
		Rerank:    LocalFeatureReranker{},
	}
	if r.dimension != StorageEmbeddingDim {
		providers.Embedding = storageEmbedder{providers.Embedding}
	}

	configuredBase, chatKey := r.endpoint(cfg, "openai_base_url", "openai_api_key")
	base := configuredBase
	if base == "" {
		base = "https://api.openai.com/v1"
	}
	if chatKey != "" {
		providers.ChatConfigured = true
		providers.Chat = httpProvider{client: r.client, url: strings.TrimRight(base, "/") + "/chat/completions",
			key: chatKey, model: r.setting(cfg, "openai_chat_model", "gpt-4o-mini")}
	}

	const defaultEmbeddingModel = "text-embedding-3-small"
	embedURL, embedKey := r.endpoint(cfg, "embedding_api_url", "embedding_api_key")
	explicitModel := r.setting(cfg, "embedding_model", "")
	if embeddingModel != "" && embeddingModel != "local-hash-384" {
		explicitModel = embeddingModel
	}
	if embedURL == "" && embedKey == "" {
		// 自定义 Chat 服务需要指定 Embedding 模型或地址，才能复用其服务。
		if configuredBase == "" || sameOrigin(base, "https://api.openai.com") || explicitModel != "" {
			embedURL, embedKey = strings.TrimRight(base, "/")+"/embeddings", chatKey
		}
	} else if embedURL != "" {
		// 自定义地址只接收同服务的密钥，防止租户地址获得部署环境中的密钥。
		if embedKey == "" && sameOrigin(embedURL, base) {
			embedKey = chatKey
		}
		embedURL = endpointPath(embedURL, "embeddings")
	} else {
		embedURL = strings.TrimRight(base, "/") + "/embeddings"
	}
	if embedKey != "" {
		name := explicitModel
		if name == "" {
			name = defaultEmbeddingModel
		}
		providers.Embedding = httpProvider{client: r.client, url: embedURL, key: embedKey, model: name, dimension: r.dimension}
		if r.dimension != StorageEmbeddingDim {
			providers.Embedding = storageEmbedder{providers.Embedding}
		}
	}

	rerankURL, rerankKey := r.endpoint(cfg, "rerank_api_url", "rerank_api_key")
	if rerankURL != "" && rerankKey != "" {
		providers.Rerank = httpProvider{client: r.client, url: endpointPath(rerankURL, "rerank"), key: rerankKey,
			model: r.setting(cfg, "rerank_model", ""), rerankFormat: r.setting(cfg, "rerank_api_format", "compatible")}
	}
	vlmURL, vlmKey := r.endpoint(cfg, "vlm_api_url", "vlm_api_key")
	if vlmURL != "" {
		providers.VLM = httpProvider{client: r.client, url: vlmURL, key: vlmKey, model: r.setting(cfg, "vlm_model", "")}
	}
	return providers, nil
}

func (r *ProviderResolver) setting(cfg model.ModelConfig, field, defaultValue string) string {
	if value := strings.TrimSpace(cfg[field]); value != "" {
		return value
	}
	if value := r.environment[field]; value != "" {
		return value
	}
	return defaultValue
}

func (r *ProviderResolver) endpoint(cfg model.ModelConfig, urlField, keyField string) (string, string) {
	if endpoint := strings.TrimSpace(cfg[urlField]); endpoint != "" {
		return endpoint, strings.TrimSpace(cfg[keyField])
	}
	return r.environment[urlField], r.setting(cfg, keyField, "")
}

func endpointPath(endpoint, method string) string {
	parsed, err := url.Parse(endpoint)
	if err == nil && (parsed.Path == "" || parsed.Path == "/" || strings.TrimRight(parsed.Path, "/") == "/v1" || strings.TrimRight(parsed.Path, "/") == "/v2") {
		parsed.Path = strings.TrimRight(parsed.Path, "/") + "/" + method
		return parsed.String()
	}
	return endpoint
}

func sameOrigin(endpoint, base string) bool {
	a, aErr := url.Parse(endpoint)
	b, bErr := url.Parse(base)
	return aErr == nil && bErr == nil && a.Scheme == b.Scheme && a.Host == b.Host
}

type storageEmbedder struct{ EmbeddingProvider }

func (e storageEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	vectors, err := e.EmbeddingProvider.Embed(ctx, texts)
	if err != nil {
		return nil, err
	}
	for i := range vectors {
		vectors[i] = AdaptEmbedding(vectors[i], StorageEmbeddingDim)
	}
	return vectors, nil
}

type unavailableChat struct{}

var ErrChatNotConfigured = errors.New("需要配置外部 Chat Completions 服务")

func (unavailableChat) Chat(context.Context, ChatRequest) (ChatResponse, error) {
	return ChatResponse{}, ErrChatNotConfigured
}

func (unavailableChat) ChatStream(context.Context, ChatRequest, func(ChatResponse) error) (ChatResponse, error) {
	return ChatResponse{}, ErrChatNotConfigured
}
