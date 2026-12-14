package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"

	"github.com/chenpeng/knopilot/internal/model"
	"github.com/chenpeng/knopilot/internal/repository"
)

type WebSearch struct {
	tenants  *repository.TenantRepository
	client   *http.Client
	defaults model.ModelConfig
}

type webHit struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
	Content string `json:"content,omitempty"`
	Link    string `json:"link,omitempty"`
}

var errPublicSearchChallenge = errors.New("公开搜索要求验证")

func NewWebSearch(tenants *repository.TenantRepository) *WebSearch {
	env := model.ModelConfig{}
	for _, key := range []string{"web_search_api_key", "web_search_api_url", "web_search_provider"} {
		env[key] = strings.TrimSpace(os.Getenv(strings.ToUpper(key)))
	}
	return &WebSearch{tenants: tenants, defaults: env, client: &http.Client{
		Timeout:       8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (t scopedTools) webSearch(ctx context.Context, raw json.RawMessage) (*ToolResult, error) {
	var input struct {
		Query string `json:"query"`
		TopK  int    `json:"top_k"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return nil, err
	}
	if input.TopK == 0 {
		input.TopK = 5
	}
	results, err := t.deps.Web.search(ctx, t.scope.TenantID, input.Query, input.TopK)
	if err != nil {
		return nil, err
	}
	var out strings.Builder
	for _, hit := range results {
		fmt.Fprintf(&out, "%s\n%s\n%s\n\n", hit.Title, hit.URL, hit.Snippet)
	}
	if len(results) == 0 {
		out.WriteString("网页搜索未返回结果。")
	}
	return &ToolResult{Success: true, Output: strings.TrimSpace(out.String()), Data: map[string]any{"results": results}}, nil
}

func (s *WebSearch) search(ctx context.Context, tenantID, query string, limit int) ([]webHit, error) {
	tenant, err := s.tenants.Get(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	cfg := tenant.ModelConfig
	endpoint, key, provider := strings.TrimSpace(cfg["web_search_api_url"]),
		strings.TrimSpace(cfg["web_search_api_key"]), strings.ToLower(strings.TrimSpace(cfg["web_search_provider"]))
	if endpoint == "" && key == "" && provider == "" {
		endpoint = s.defaults["web_search_api_url"]
		key = s.defaults["web_search_api_key"]
		provider = strings.ToLower(s.defaults["web_search_provider"])
	}
	if key == "" {
		return s.searchPublic(ctx, query, limit)
	}
	if provider == "" {
		provider = "tavily"
		if endpoint != "" {
			provider = "custom"
		}
	}
	fields := map[string]any{"query": query, "max_results": limit}
	switch provider {
	case "tavily":
		if endpoint == "" {
			endpoint = "https://api.tavily.com/search"
		}
	case "serper":
		if endpoint == "" {
			endpoint = "https://google.serper.dev/search"
		}
		fields = map[string]any{"q": query, "num": limit}
	case "custom":
		if endpoint == "" {
			return nil, fmt.Errorf("自定义搜索需要配置 API 地址")
		}
	default:
		return nil, fmt.Errorf("搜索服务配置无效")
	}
	body, err := json.Marshal(fields)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if provider == "serper" {
		req.Header.Set("X-API-KEY", key)
	} else {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("搜索服务返回 HTTP %d", resp.StatusCode)
	}
	var response struct {
		Results []webHit `json:"results"`
		Organic []webHit `json:"organic"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&response); err != nil {
		return nil, err
	}
	hits := append(response.Results, response.Organic...)
	result := make([]webHit, 0, min(limit, len(hits)))
	for _, hit := range hits {
		if len(result) == limit {
			break
		}
		if hit.URL == "" {
			hit.URL = hit.Link
		}
		if hit.Snippet == "" {
			hit.Snippet = hit.Content
		}
		if page, err := url.Parse(hit.URL); err == nil && page.Host != "" && (page.Scheme == "https" || page.Scheme == "http") {
			result = append(result, webHit{Title: hit.Title, URL: hit.URL, Snippet: hit.Snippet})
		}
	}
	return result, nil
}

func (s *WebSearch) searchPublic(ctx context.Context, query string, limit int) ([]webHit, error) {
	search, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	results, err := s.searchHTML(search, query, limit)
	if err != nil && !errors.Is(err, errPublicSearchChallenge) {
		return nil, err
	}
	if len(results) > 0 {
		return results, nil
	}
	return s.searchInstant(search, query, limit)
}

func (s *WebSearch) searchHTML(ctx context.Context, query string, limit int) ([]webHit, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://html.duckduckgo.com/html/?"+url.Values{"q": {query}}.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
		return nil, errPublicSearchChallenge
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("公开搜索返回 HTTP %d", resp.StatusCode)
	}
	html, err := goquery.NewDocumentFromReader(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, err
	}
	results := make([]webHit, 0, limit)
	html.Find(".result").EachWithBreak(func(_ int, element *goquery.Selection) bool {
		if len(results) == limit {
			return false
		}
		link := element.Find(".result__a")
		raw, _ := link.Attr("href")
		parsed, err := url.Parse(raw)
		if err != nil {
			return true
		}
		if target := parsed.Query().Get("uddg"); target != "" {
			parsed, err = url.Parse(target)
			if err != nil {
				return true
			}
		}
		if parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
			return true
		}
		results = append(results, webHit{Title: strings.TrimSpace(link.Text()), URL: parsed.String(),
			Snippet: strings.TrimSpace(element.Find(".result__snippet").Text())})
		return true
	})
	return results, nil
}

type publicTopic struct {
	FirstURL string
	Text     string
	Topics   []publicTopic
}

func (s *WebSearch) searchInstant(ctx context.Context, query string, limit int) ([]webHit, error) {
	params := url.Values{"q": {query}, "format": {"json"}, "no_html": {"1"}, "no_redirect": {"1"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.duckduckgo.com/?"+params.Encode(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusAccepted {
		return nil, fmt.Errorf("公开搜索返回 HTTP %d", resp.StatusCode)
	}
	var instant struct {
		Heading       string
		AbstractURL   string
		AbstractText  string
		Results       []publicTopic
		RelatedTopics []publicTopic
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&instant); err != nil {
		return nil, err
	}
	result := make([]webHit, 0, limit)
	seen := make(map[string]bool)
	appendResult := func(title, link, snippet string) {
		if len(result) == limit || seen[link] {
			return
		}
		page, err := url.Parse(link)
		if err != nil || page.Host == "" || (page.Scheme != "https" && page.Scheme != "http") {
			return
		}
		seen[link] = true
		result = append(result, webHit{Title: title, URL: link, Snippet: snippet})
	}
	appendResult(instant.Heading, instant.AbstractURL, instant.AbstractText)
	var appendTopics func([]publicTopic)
	appendTopics = func(topics []publicTopic) {
		for _, topic := range topics {
			if len(result) == limit {
				return
			}
			title, _, _ := strings.Cut(topic.Text, " - ")
			appendResult(title, topic.FirstURL, topic.Text)
			appendTopics(topic.Topics)
		}
	}
	appendTopics(instant.Results)
	appendTopics(instant.RelatedTopics)
	return result, nil
}
