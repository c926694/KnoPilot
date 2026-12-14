package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/chenpeng/knopilot/internal/agent/compaction"
	"github.com/chenpeng/knopilot/internal/llm"
	"github.com/chenpeng/knopilot/internal/memory"
	"github.com/chenpeng/knopilot/internal/model"
	"github.com/chenpeng/knopilot/internal/pkg/textutil"
)

type LocalPlanner struct{}

type plannedTool struct {
	name string
	args map[string]any
}

type plannerObservation struct {
	name   string
	result toolObservation
}

func (LocalPlanner) Chat(ctx context.Context, request llm.ChatRequest) (llm.ChatResponse, error) {
	if err := ctx.Err(); err != nil {
		return llm.ChatResponse{}, err
	}
	query, observations := plannerHistory(request.Messages)
	available := make(map[string]bool, len(request.Tools))
	for _, tool := range request.Tools {
		available[tool.Function.Name] = true
	}
	step, answer := planLocal(query, observations, available)
	response := llm.ChatResponse{Message: llm.Message{Role: "assistant"}, FinishReason: "stop"}
	if step.name != "" && available[step.name] {
		arguments, err := json.Marshal(step.args)
		if err != nil {
			return response, err
		}
		response.Message.ReasoningContent = "将调用 " + step.name + " 获取本轮所需的信息。"
		response.Message.ToolCalls = []llm.ToolCall{{ID: uuid.NewString(), Type: "function",
			Function: llm.FunctionCall{Name: step.name, Arguments: string(arguments)}}}
		response.FinishReason = "tool_calls"
	} else {
		response.Message.ReasoningContent = "根据本轮工具返回的资料整理回答。"
		response.Message.Content = answer
	}
	estimator := compaction.NewTokenEstimator()
	for _, message := range request.Messages {
		response.Usage.PromptTokens += estimator.EstimateString(message.Content) + 4
	}
	response.Usage.CompletionTokens = estimator.EstimateString(response.Message.ReasoningContent + response.Message.Content)
	for _, call := range response.Message.ToolCalls {
		response.Usage.CompletionTokens += estimator.EstimateString(call.Function.Arguments)
	}
	response.Usage.TotalTokens = response.Usage.PromptTokens + response.Usage.CompletionTokens
	return response, nil
}

func (p LocalPlanner) ChatStream(ctx context.Context, request llm.ChatRequest, onDelta func(llm.ChatResponse) error) (llm.ChatResponse, error) {
	response, err := p.Chat(ctx, request)
	if err != nil || onDelta == nil {
		return response, err
	}
	if err := onDelta(llm.ChatResponse{Message: llm.Message{ReasoningContent: response.Message.ReasoningContent}}); err != nil {
		return response, err
	}
	for _, call := range response.Message.ToolCalls {
		head := call
		head.Function.Arguments = ""
		if err := onDelta(llm.ChatResponse{Message: llm.Message{ToolCalls: []llm.ToolCall{head}}}); err != nil {
			return response, err
		}
		for _, part := range streamParts(call.Function.Arguments, 24) {
			fragment := llm.ToolCall{Index: call.Index, Function: llm.FunctionCall{Arguments: part}}
			if err := onDelta(llm.ChatResponse{Message: llm.Message{ToolCalls: []llm.ToolCall{fragment}}}); err != nil {
				return response, err
			}
		}
	}
	for _, part := range streamParts(response.Message.Content, 40) {
		if err := onDelta(llm.ChatResponse{Message: llm.Message{Content: part}}); err != nil {
			return response, err
		}
	}
	return response, onDelta(llm.ChatResponse{FinishReason: response.FinishReason, Usage: response.Usage})
}

func streamParts(value string, limit int) []string {
	parts := make([]string, 0)
	for len(value) > 0 {
		end, count := 0, 0
		for end < len(value) && count < limit {
			_, size := utf8.DecodeRuneInString(value[end:])
			end += size
			count++
		}
		parts = append(parts, value[:end])
		value = value[end:]
	}
	return parts
}

func plannerHistory(messages []llm.Message) (string, []plannerObservation) {
	var query string
	var results []plannerObservation
	names := make(map[string]string)
	for _, message := range messages {
		switch message.Role {
		case "user":
			query = message.Content
			results = results[:0]
			clear(names)
		case "assistant":
			for _, call := range message.ToolCalls {
				names[call.ID] = call.Function.Name
			}
		case "tool":
			var result toolObservation
			if err := json.Unmarshal([]byte(message.Content), &result); err == nil {
				results = append(results, plannerObservation{names[message.ToolCallID], result})
			}
		}
	}
	return query, results
}

var objectID = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}\b`)
var pageRange = regexp.MustCompile(`(?i)(?:第\s*|pages?\s*)(\d+)\s*(?:(?:至|到|[-–])\s*(\d+)\s*)?页?`)
var sqlQuery = regexp.MustCompile("(?is)(?:^|\\s|[：:`])((?:select|with)\\s.+)$")

func planLocal(query string, observations []plannerObservation, available map[string]bool) (plannedTool, string) {
	var empty plannedTool
	run := func(name string, args map[string]any) (plannedTool, string) { return plannedTool{name, args}, "" }
	last := func(name string) (toolObservation, bool) {
		for i := len(observations) - 1; i >= 0; i-- {
			if observations[i].name == name {
				return observations[i].result, true
			}
		}
		return toolObservation{}, false
	}
	lower := strings.ToLower(query)
	if len(available) == 0 {
		if result, ok := last("search_knowledge"); ok && result.Data["retry_recommended"] == true {
			return empty, "暂时未找到足以回答问题的知识库证据。"
		}
		return empty, answerFromObservations(observations)
	}
	if content, save := memory.ExplicitSaveRequest(query); available["save_memory"] && save {
		if result, ok := last("save_memory"); ok {
			return empty, formatObservation(result)
		}
		if content == "" {
			return empty, "请提供要保存到长期记忆的内容。"
		}
		category := "fact"
		if containsPhrase(content, "喜欢", "偏好", "prefer") {
			category = "preference"
		}
		if containsPhrase(content, "习惯", "每天", "通常", "usually") {
			category = "habit"
		}
		return run("save_memory", map[string]any{"content": content, "category": category})
	}
	if available["update_chunk_content"] && containsPhrase(lower, "update_chunk_content", "修正分片", "修改分片", "更新分片", "update chunk", "edit chunk") {
		if result, ok := last("update_chunk_content"); ok {
			return empty, formatObservation(result)
		}
		id := objectID.FindString(query)
		tail := query
		if id != "" {
			_, tail, _ = strings.Cut(query, id)
		}
		content := afterPhrase(tail, "修改为", "修正为", "更新为", "替换为", "改成", "改为", "正文：", "正文:", " to ", "为", "：", ":")
		if id == "" || content == "" {
			return empty, "请提供要修改的分片标识和新正文。"
		}
		return run("update_chunk_content", map[string]any{"chunk_id": id, "content": content})
	}
	if available["memory_search"] && containsPhrase(lower, "memory_search", "我的偏好", "我喜欢", "我习惯", "记得我", "长期记忆", "我平时", "my preference", "what do i like", "do you remember") &&
		containsPhrase(lower, "?", "？", "什么", "哪些", "吗", "告诉我", "查询", "查找", "memory_search", "what") {
		if result, ok := last("memory_search"); ok {
			return empty, formatObservation(result)
		}
		return run("memory_search", map[string]any{"query": focusedQuery(query)})
	}
	if containsPhrase(lower, "搜索网页", "上网搜索", "联网搜索", "网上查", "web_search", "search the web", "最新消息", "最新资讯") && available["web_search"] {
		if result, ok := last("web_search"); ok {
			return empty, formatObservation(result)
		}
		return run("web_search", map[string]any{"query": focusedQuery(query)})
	}

	read := containsPhrase(lower, "read_document", "阅读", "全文", "原文", "连续正文", "read document", "第") && (pageRange.MatchString(query) || containsPhrase(lower, "文档", "全文", "原文", "document"))
	table := containsPhrase(lower, "analyze_table", "select ", "平均值", "汇总", "aggregate", "分析表格") ||
		!read && containsPhrase(lower, ".csv", ".xlsx", "excel", "表格", "销售表", "数据表")
	directory := containsPhrase(lower, "list_documents", "列出文档", "有哪些文档", "文档目录", "文件列表", "列出文件", "list documents")
	if table || read || directory {
		list, listed := last("list_documents")
		if directory && !table && !read {
			if listed {
				return empty, formatObservation(list)
			}
			args := map[string]any{}
			if keyword := afterPhrase(query, "关键词：", "关键字：", "keyword:"); keyword != "" {
				args["keyword"] = keyword
			}
			return run("list_documents", args)
		}
		docID := objectID.FindString(query)
		if docID == "" && !listed {
			return run("list_documents", map[string]any{})
		}
		if docID == "" {
			docID = chooseDocument(query, list, table)
		}
		if docID == "" {
			return empty, "未能确定要读取的文档，请提供文件名或文档标识。"
		}
		if table {
			if result, found := last("analyze_table"); found {
				if !result.Success {
					return empty, formatObservation(result)
				}
				if _, isSchema := schemaColumns(result); !isSchema || containsPhrase(lower, "字段", "表头", "列名", "schema") {
					return empty, formatObservation(result)
				}
				return run("analyze_table", map[string]any{"doc_id": docID, "action": "query", "sql": tableStatement(query, result)})
			}
			return run("analyze_table", map[string]any{"doc_id": docID, "action": "schema"})
		}
		if result, ok := last("read_document"); ok {
			if result.Success {
				return empty, textutil.TruncateRunes(result.Output, 1600)
			}
			return empty, formatObservation(result)
		}
		args := map[string]any{"doc_id": docID}
		if pages := pageRange.FindStringSubmatch(query); len(pages) > 0 {
			start, _ := strconv.Atoi(pages[1])
			end := start
			if pages[2] != "" {
				end, _ = strconv.Atoi(pages[2])
			}
			args["start_page"], args["end_page"] = start, end
		}
		return run("read_document", args)
	}

	if available["search_knowledge"] {
		attempts := 0
		var latest toolObservation
		for _, entry := range observations {
			if entry.name == "search_knowledge" {
				attempts++
				latest = entry.result
			}
		}
		if attempts == 0 {
			return run("search_knowledge", map[string]any{"query": query, "mode": "hybrid", "top_k": 4})
		}
		if latest.Success && latest.Data["retry_recommended"] != true {
			return empty, formatObservation(latest)
		}
		if attempts == 1 {
			return run("search_knowledge", map[string]any{"query": focusedQuery(query), "mode": "keyword", "top_k": 8})
		}
		if available["web_search"] {
			if web, ok := last("web_search"); ok {
				return empty, formatObservation(web)
			}
			return run("web_search", map[string]any{"query": focusedQuery(query)})
		}
		return empty, "暂时未找到足以回答问题的知识库证据。"
	}
	return empty, answerFromObservations(observations)
}

func chooseDocument(query string, list toolObservation, table bool) string {
	raw, ok := list.Data["documents"].([]any)
	if !ok {
		return ""
	}
	lower := strings.ToLower(query)
	var candidates []string
	for _, entry := range raw {
		doc, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		name, _ := doc["filename"].(string)
		id, _ := doc["doc_id"].(string)
		if table && !containsPhrase(strings.ToLower(name), ".csv", ".xlsx") {
			continue
		}
		if name != "" && strings.Contains(lower, strings.ToLower(name)) {
			return id
		}
		if id != "" {
			candidates = append(candidates, id)
		}
	}
	if len(candidates) == 1 {
		return candidates[0]
	}
	return ""
}

func tableStatement(query string, result toolObservation) string {
	if sql := sqlQuery.FindStringSubmatch(strings.TrimSpace(query)); len(sql) > 0 {
		return strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(sql[1]), "```"))
	}
	lower := strings.ToLower(query)
	columns, _ := schemaColumns(result)
	operation, alias := "", ""
	switch {
	case containsPhrase(lower, "平均", "average", "mean"):
		operation, alias = "AVG", "average"
	case containsPhrase(lower, "总和", "合计", "汇总", "总额", "求和", "sum", "total"):
		operation, alias = "SUM", "total"
	case containsPhrase(lower, "最大", "最高", "maximum", "max"):
		operation, alias = "MAX", "maximum"
	case containsPhrase(lower, "最小", "最低", "minimum", "min"):
		operation, alias = "MIN", "minimum"
	}
	if operation != "" {
		column := ""
		for _, item := range columns {
			if item.Type == "TEXT" {
				continue
			}
			if column == "" {
				column = item.Name
			}
			if strings.Contains(lower, strings.ToLower(item.Name)) {
				column = item.Name
				break
			}
		}
		if column != "" {
			expression := fmt.Sprintf("%s(\"%s\") AS %s", operation, strings.ReplaceAll(column, `"`, `""`), alias)
			if containsPhrase(lower, "每个工作表", "按工作表", "各工作表", "by sheet") {
				for _, item := range columns {
					if item.Name == "__sheet_name" {
						return "SELECT __sheet_name, " + expression + " FROM dataset GROUP BY __sheet_name ORDER BY __sheet_name"
					}
				}
			}
			return "SELECT " + expression + " FROM dataset"
		}
	}
	if containsPhrase(lower, "多少行", "几行", "统计", "记录数", "count", "how many", "条记录") {
		return "SELECT COUNT(*) AS row_count FROM dataset"
	}
	return "SELECT * FROM dataset LIMIT 5"
}

func schemaColumns(result toolObservation) ([]struct{ Name, Type string }, bool) {
	raw, ok := result.Data["columns"].([]any)
	if !ok || len(raw) == 0 {
		return nil, false
	}
	var columns []struct{ Name, Type string }
	for _, entry := range raw {
		item, ok := entry.(map[string]any)
		if !ok {
			return nil, false
		}
		name, _ := item["name"].(string)
		kind, _ := item["type"].(string)
		columns = append(columns, struct{ Name, Type string }{name, kind})
	}
	return columns, true
}

func formatObservation(result toolObservation) string {
	if !result.Success {
		return "工具未完成请求。" + result.Error
	}
	raw, ok := result.Data["citations"].([]any)
	if !ok || len(raw) == 0 {
		return textutil.TruncateRunes(result.Output, 1600)
	}
	var sources []model.Citation
	encoded, err := json.Marshal(raw)
	if err != nil || json.Unmarshal(encoded, &sources) != nil {
		return textutil.TruncateRunes(result.Output, 1600)
	}
	if rows, ok := result.Data["rows"]; ok {
		data, err := json.Marshal(rows)
		columns, columnErr := json.Marshal(result.Data["columns"])
		if err == nil && columnErr == nil {
			if _, schema := schemaColumns(result); schema {
				return fmt.Sprintf("%s 的字段与类型为 %s，样例为 %s [%d]", sources[0].DocName,
					textutil.TruncateRunes(string(columns), 500), textutil.TruncateRunes(string(data), 800), sources[0].Index)
			}
			return fmt.Sprintf("%s 的查询结果 %s 为 %s [%d]", sources[0].DocName,
				textutil.TruncateRunes(string(columns), 300), textutil.TruncateRunes(string(data), 1000), sources[0].Index)
		}
	}
	var answer strings.Builder
	for _, source := range sources[:min(len(sources), 3)] {
		snippet := strings.Join(strings.Fields(source.Snippet), " ")
		fmt.Fprintf(&answer, "%s %s [%d]\n", source.DocName, textutil.TruncateRunes(snippet, 260), source.Index)
	}
	return strings.TrimSpace(answer.String())
}

func answerFromObservations(items []plannerObservation) string {
	for i := len(items) - 1; i >= 0; i-- {
		if text := formatObservation(items[i].result); text != "" {
			return text
		}
	}
	return "当前会话尚无可用证据。"
}

func focusedQuery(query string) string {
	replacements := strings.NewReplacer("请帮我", " ", "请告诉我", " ", "请问", " ", "帮我", " ", "搜索网页", " ", "联网搜索", " ",
		"知识库中", " ", "根据知识库", " ", "是什么", " ", "有哪些", " ", "什么", " ", "我喜欢", "喜欢", "我习惯", "习惯",
		"是否", " ", "吗", " ", "？", " ", "?", " ", "。", " ", "，", " ", ",", " ")
	result := strings.Join(strings.Fields(replacements.Replace(query)), " ")
	if result == "" {
		return strings.TrimSpace(query)
	}
	return result
}

func containsPhrase(value string, phrases ...string) bool {
	for _, phrase := range phrases {
		if strings.Contains(value, phrase) {
			return true
		}
	}
	return false
}

func afterPhrase(value string, phrases ...string) string {
	for _, phrase := range phrases {
		if index := strings.Index(strings.ToLower(value), phrase); index >= 0 {
			return strings.TrimSpace(strings.TrimLeft(value[index+len(phrase):], " ：:，,"))
		}
	}
	return ""
}
