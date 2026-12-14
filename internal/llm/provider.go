package llm

import (
	"context"
	"encoding/json"
)

const StorageEmbeddingDim = 384

type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type ToolCall struct {
	Index    int          `json:"index,omitempty"`
	ID       string       `json:"id,omitempty"`
	Type     string       `json:"type,omitempty"`
	Function FunctionCall `json:"function"`
}

type FunctionDefinition struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

type ToolDefinition struct {
	Type     string             `json:"type"`
	Function FunctionDefinition `json:"function"`
}

type Message struct {
	Role             string     `json:"role"`
	Content          string     `json:"content,omitempty"`
	ReasoningContent string     `json:"reasoning_content,omitempty"`
	ToolCalls        []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID       string     `json:"tool_call_id,omitempty"`
}

type ChatRequest struct {
	Messages    []Message        `json:"messages"`
	Tools       []ToolDefinition `json:"tools,omitempty"`
	ToolChoice  any              `json:"tool_choice,omitempty"`
	Temperature *float64         `json:"temperature,omitempty"`
	MaxTokens   int              `json:"max_tokens,omitempty"`
}

type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

type ChatResponse struct {
	Message      Message
	FinishReason string
	Usage        Usage
}

type ChatProvider interface {
	Chat(ctx context.Context, request ChatRequest) (ChatResponse, error)
	ChatStream(ctx context.Context, request ChatRequest, onDelta func(ChatResponse) error) (ChatResponse, error)
}

type EmbeddingProvider interface {
	Embed(ctx context.Context, texts []string) ([][]float32, error)
}

func EmbedBatches(ctx context.Context, provider EmbeddingProvider, texts []string) ([][]float32, error) {
	const batchSize = 64
	vectors := make([][]float32, 0, len(texts))
	for start := 0; start < len(texts); start += batchSize {
		end := min(start+batchSize, len(texts))
		batch, err := provider.Embed(ctx, texts[start:end])
		if err != nil {
			return nil, err
		}
		vectors = append(vectors, batch...)
	}
	return vectors, nil
}

type RerankScore struct {
	Index int     `json:"index"`
	Score float64 `json:"score"`
}

type RerankProvider interface {
	Rerank(ctx context.Context, query string, docs []string) ([]RerankScore, error)
}

type VLMSection struct {
	HeadingPath string `json:"heading_path"`
	PageNum     int    `json:"page_num"`
	Content     string `json:"content"`
}

type VLMDocument struct {
	Title     string       `json:"title"`
	PageCount int          `json:"page_count"`
	Sections  []VLMSection `json:"sections"`
}

type VLMParserProvider interface {
	Parse(ctx context.Context, filename string, content []byte) (VLMDocument, error)
}
