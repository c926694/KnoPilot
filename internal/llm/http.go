package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"slices"
	"strings"

	sse "github.com/tmaxmax/go-sse"
)

type httpProvider struct {
	client       *http.Client
	url          string
	key          string
	model        string
	dimension    int
	rerankFormat string
}

func (p httpProvider) post(ctx context.Context, contentType, accept string, input io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.url, input)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", accept)
	if p.key != "" {
		req.Header.Set("Authorization", "Bearer "+p.key)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		resp.Body.Close()
		return nil, fmt.Errorf("外部模型服务返回 HTTP %d", resp.StatusCode)
	}
	return resp, nil
}

func (p httpProvider) postJSON(ctx context.Context, accept string, input any) (*http.Response, error) {
	body, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	return p.post(ctx, "application/json", accept, bytes.NewReader(body))
}

func (p httpProvider) decodeJSON(ctx context.Context, input, output any) error {
	resp, err := p.postJSON(ctx, "application/json", input)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return json.NewDecoder(resp.Body).Decode(output)
}

type chatPayload struct {
	ChatRequest
	Model         string         `json:"model"`
	Stream        bool           `json:"stream"`
	StreamOptions *streamOptions `json:"stream_options,omitempty"`
}

type streamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type chatEnvelope struct {
	Choices []struct {
		Message      Message `json:"message"`
		Delta        Message `json:"delta"`
		FinishReason string  `json:"finish_reason"`
	} `json:"choices"`
	Usage Usage `json:"usage"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func (p httpProvider) Chat(ctx context.Context, request ChatRequest) (ChatResponse, error) {
	var response chatEnvelope
	if err := p.decodeJSON(ctx, chatPayload{ChatRequest: request, Model: p.model}, &response); err != nil {
		return ChatResponse{}, err
	}
	if response.Error != nil || len(response.Choices) == 0 {
		return ChatResponse{}, fmt.Errorf("外部模型未返回有效的 Chat Completion")
	}
	choice := response.Choices[0]
	return ChatResponse{Message: choice.Message, FinishReason: choice.FinishReason, Usage: response.Usage}, nil
}

func (p httpProvider) ChatStream(ctx context.Context, request ChatRequest, onDelta func(ChatResponse) error) (ChatResponse, error) {
	resp, err := p.postJSON(ctx, "text/event-stream", chatPayload{
		ChatRequest: request, Model: p.model, Stream: true, StreamOptions: &streamOptions{IncludeUsage: true},
	})
	if err != nil {
		return ChatResponse{}, err
	}
	defer resp.Body.Close()

	result := ChatResponse{Message: Message{Role: "assistant"}}
	var content, reasoning strings.Builder
	calls := make(map[int]ToolCall)
	for event, err := range sse.Read(resp.Body, &sse.ReadConfig{MaxEventSize: 2 << 20}) {
		if err != nil {
			return ChatResponse{}, err
		}
		if event.Data == "[DONE]" {
			break
		}
		if event.Data == "" {
			continue
		}
		var envelope chatEnvelope
		if err := json.Unmarshal([]byte(event.Data), &envelope); err != nil {
			return ChatResponse{}, err
		}
		if envelope.Error != nil {
			return ChatResponse{}, fmt.Errorf("外部模型未完成流式 Chat Completion")
		}
		delta := ChatResponse{Usage: envelope.Usage}
		if envelope.Usage.TotalTokens != 0 {
			result.Usage = envelope.Usage
		}
		if len(envelope.Choices) > 0 {
			choice := envelope.Choices[0]
			delta.Message, delta.FinishReason = choice.Delta, choice.FinishReason
			content.WriteString(delta.Message.Content)
			reasoning.WriteString(delta.Message.ReasoningContent)
			if delta.FinishReason != "" {
				result.FinishReason = delta.FinishReason
			}
			for _, fragment := range delta.Message.ToolCalls {
				call := calls[fragment.Index]
				call.Index = fragment.Index
				call.ID += fragment.ID
				if fragment.Type != "" {
					call.Type = fragment.Type
				}
				call.Function.Name += fragment.Function.Name
				call.Function.Arguments += fragment.Function.Arguments
				calls[fragment.Index] = call
			}
		}
		if onDelta != nil {
			if err := onDelta(delta); err != nil {
				return ChatResponse{}, err
			}
		}
	}
	if result.FinishReason == "" {
		return ChatResponse{}, io.ErrUnexpectedEOF
	}
	result.Message.Content = content.String()
	result.Message.ReasoningContent = reasoning.String()
	for _, call := range calls {
		result.Message.ToolCalls = append(result.Message.ToolCalls, call)
	}
	slices.SortFunc(result.Message.ToolCalls, func(a, b ToolCall) int { return a.Index - b.Index })
	return result, nil
}

func (p httpProvider) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	result := make([][]float32, len(texts))
	if len(texts) == 0 {
		return result, nil
	}
	var response struct {
		Data []struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	request := struct {
		Input []string `json:"input"`
		Model string   `json:"model"`
	}{texts, p.model}
	if err := p.decodeJSON(ctx, request, &response); err != nil {
		return nil, err
	}
	if len(response.Data) != len(texts) {
		return nil, fmt.Errorf("外部 Embedding 服务返回的向量数量与输入不一致")
	}
	for _, item := range response.Data {
		if item.Index < 0 || item.Index >= len(texts) || result[item.Index] != nil || len(item.Embedding) == 0 {
			return nil, fmt.Errorf("外部 Embedding 服务返回无效的向量或序号")
		}
		result[item.Index] = AdaptEmbedding(item.Embedding, p.dimension)
	}
	return result, nil
}

type rerankItem struct {
	Index          int      `json:"index"`
	RelevanceScore *float64 `json:"relevance_score"`
	Score          *float64 `json:"score"`
}

func (p httpProvider) Rerank(ctx context.Context, query string, docs []string) ([]RerankScore, error) {
	var items []rerankItem
	switch p.rerankFormat {
	case "tei":
		request := struct {
			Query string   `json:"query"`
			Texts []string `json:"texts"`
		}{query, docs}
		if err := p.decodeJSON(ctx, request, &items); err != nil {
			return nil, err
		}
	case "compatible":
		request := struct {
			Query     string   `json:"query"`
			Documents []string `json:"documents"`
			Model     string   `json:"model,omitempty"`
			TopN      int      `json:"top_n"`
		}{query, docs, p.model, len(docs)}
		var response struct {
			Results []rerankItem `json:"results"`
		}
		if err := p.decodeJSON(ctx, request, &response); err != nil {
			return nil, err
		}
		items = response.Results
	default:
		return nil, fmt.Errorf("RERANK_API_FORMAT 必须为 compatible 或 tei")
	}
	if len(items) != len(docs) {
		return nil, fmt.Errorf("外部 Rerank 服务返回的分数数量与输入不一致")
	}
	result := make([]RerankScore, 0, len(docs))
	seen := make(map[int]bool, len(docs))
	logits := false
	for _, item := range items {
		score := item.RelevanceScore
		if score == nil {
			score = item.Score
		}
		if item.Index < 0 || item.Index >= len(docs) || seen[item.Index] || score == nil {
			return nil, fmt.Errorf("外部 Rerank 服务返回无效的分数或序号")
		}
		seen[item.Index] = true
		logits = logits || *score < 0 || *score > 1
		result = append(result, RerankScore{Index: item.Index, Score: *score})
	}
	if logits {
		for i := range result {
			result[i].Score = 1 / (1 + math.Exp(-result[i].Score))
		}
	}
	return result, nil
}

func (p httpProvider) Parse(ctx context.Context, filename string, content []byte) (VLMDocument, error) {
	var input bytes.Buffer
	form := multipart.NewWriter(&input)
	file, err := form.CreateFormFile("file", filename)
	if err != nil {
		return VLMDocument{}, err
	}
	if _, err := file.Write(content); err != nil {
		return VLMDocument{}, err
	}
	if p.model != "" {
		if err := form.WriteField("model", p.model); err != nil {
			return VLMDocument{}, err
		}
	}
	if err := form.Close(); err != nil {
		return VLMDocument{}, err
	}
	resp, err := p.post(ctx, form.FormDataContentType(), "application/json", &input)
	if err != nil {
		return VLMDocument{}, err
	}
	defer resp.Body.Close()
	var result VLMDocument
	err = json.NewDecoder(resp.Body).Decode(&result)
	return result, err
}
