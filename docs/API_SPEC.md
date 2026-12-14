# KnoPilot HTTP / SSE / MCP 接口规范

所有 REST API 挂载在 `/api/v1` 前缀下，响应统一采用 JSON 格式：
- 成功：`{"data": ...}` 或 `{"data": ..., "total": ...}`
- 失败：`{"error": "错误说明"}`

除 `/healthz`、`/api/v1/auth/register`、`/api/v1/auth/login` 与 `/mcp/:endpoint_id` 外，其余接口均需要 `Authorization: Bearer <jwt_token>` 请求头。

## 1. 健康检查与认证接口

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| `GET` | `/healthz` | 服务健康检查（校验 PostgreSQL 与 Redis 连通性） |
| `POST` | `/api/v1/auth/register` | 注册用户（`username`、`password` 非空即可，无格式限制；可选 `tenant_id` / `tenant_name` 创建或加入租户） |
| `POST` | `/api/v1/auth/login` | 登录获取 JWT（`username`、`password`，可选 `tenant_id` 默认 `default`） |
| `GET` | `/api/v1/auth/me` | 获取当前登录用户与租户信息 |
| `GET` | `/api/v1/tenant/settings` | 获取当前租户外部模型配置（API Key 脱敏返回） |
| `PUT` | `/api/v1/tenant/settings` | 更新当前租户外部模型配置（LLM / Embedding / Rerank / VLM / WebSearch） |
| `GET` | `/api/v1/tenant/runtime-status` | 获取当前租户生效的模型配置状态 |

运行时状态接口适用于当前租户内的所有已认证用户。响应为 `{"data": {...}}`，其中 `data` 包含以下字段。配置状态根据租户设置和服务启动时的环境变量计算，接口无需连接外部服务。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `chat_configured` | boolean | 是否配置外部 Chat 服务 |
| `chat_source` | string | 外部服务凭据来自 `tenant` 或 `env`，使用本地处理流程时为 `local` |
| `chat_model` | string | 生效的外部 Chat 模型，使用本地处理流程时为空字符串 |
| `chat_base_url` | string | 生效的外部 Chat 地址，省略 URL 的用户信息、查询参数和片段，使用本地处理流程时为空字符串 |
| `embedding_mode` | string | `remote` 表示外部 Embedding，`local` 表示本地 Embedding |
| `embedding_model` | string | 租户默认 Embedding 模型，本地模式为 `local-hash-384` |
| `rerank_configured` | boolean | 是否同时配置有效的外部 Rerank 地址和凭据 |
| `rerank_source` | string | 外部服务凭据来自 `tenant` 或 `env`，使用本地重排时为 `local` |
| `vlm_configured` | boolean | 是否配置 VLM 服务地址 |
| `web_search_configured` | boolean | 是否设置租户网页搜索 API Key 或环境变量 `WEB_SEARCH_API_KEY`，本地仍可使用内置公开搜索 |

## 2. 知识库与文档管理接口

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| `POST` | `/api/v1/kbs` | 创建知识库（名称、描述、可见范围、父子分块大小、重叠长度、Embedding 模型、向量/关键词权重、Rerank 开关与阈值） |
| `GET` | `/api/v1/kbs` | 列出当前用户在当前租户下有权访问的知识库（含文档数量与分片数量） |
| `GET` | `/api/v1/kbs/:kbId` | 获取知识库详情 |
| `PUT` | `/api/v1/kbs/:kbId` | 更新知识库配置 |
| `DELETE` | `/api/v1/kbs/:kbId` | 删除知识库及下属文档与分片 |
| `POST` | `/api/v1/kbs/:kbId/documents/upload` | `multipart/form-data` 上传文档（字段 `file`，可选 `overwrite=true`）；支持 SHA256 去重，上传至 MinIO 后投递 Redis 异步入库队列 |
| `GET` | `/api/v1/kbs/:kbId/documents` | 列出知识库下文档及当前异步状态（`pending/parsing/chunking/embedding/ready/failed`） |
| `GET` | `/api/v1/documents/:docId` | 获取单个文档详情 |
| `POST` | `/api/v1/documents/:docId/retry` | 重试失败文档入库（重置状态为 `pending` 并重新投递任务） |
| `DELETE` | `/api/v1/documents/:docId` | 删除文档及关联父子分片与 MinIO 对象 |
| `GET` | `/api/v1/documents/:docId/chunks` | 查看文档分片列表（支持 `chunk_type=parent|child|all` 筛选） |
| `PUT` | `/api/v1/chunks/:chunkId` | 在线修正分片内容并自动触发增量向量与 `tsvector` 重算 |
| `POST` | `/api/v1/kbs/:kbId/search` | 直接调试知识库检索（支持 `mode=hybrid|semantic|keyword`、`top_k`、`rerank`），返回原始向量/全文分数、RRF 与重排对比 |

上传单个文件，大小上限为 32 MiB。新上传、覆盖重传和失败重试返回 HTTP 202。按 SHA256 命中已有文档时返回 HTTP 200，`data` 中带有 `deduplicated: true`。知识库所有者和文档上传者可以覆盖、重试、删除和修正对应文档。

分片修正请求体为 `{"content":"修订后的正文"}`。修正子分片时同步更新其向量和全文索引。修正父分片时同时重新生成其子分片。引用继续使用原文 rune 偏移。

检索请求体为 `{"query":"链路告警","mode":"hybrid","top_k":6,"rerank":true}`，其中 `mode` 默认 `hybrid`，省略 `top_k` 和 `rerank` 时使用知识库设置。响应的 `data` 包含展开后的 `contexts`、带连续编号的 `citations` 和 `trace`。追踪记录包含 `vector_hits`、`keyword_hits`、`rrf_hits` 和 `rerank_changes`。

外部服务通过环境变量或租户 `model_config` 中对应的小写字段配置。Chat Completions 使用 `OPENAI_BASE_URL`、`OPENAI_API_KEY` 和 `OPENAI_CHAT_MODEL`。Embedding 和 Rerank 各有独立的 `*_API_URL`、`*_API_KEY`、`*_MODEL`，分别使用 OpenAI Embeddings 和 `/rerank` 协议。自定义 Chat 地址可通过 `EMBEDDING_MODEL` 指定同一服务的向量模型。缺少可用密钥时使用本地 Embedding 或 Rerank。PostgreSQL 保存 384 维归一化向量，`EMBEDDING_DIM` 可指定投影时使用的中间维度。

Rerank 默认使用 Cohere 和 Jina 格式。使用 Hugging Face Text Embeddings Inference 部署 BGE Reranker 时，设置 `RERANK_API_FORMAT=tei`。

`VLM_API_URL` 接收 `multipart/form-data` 中的 `file` 和可选 `model` 字段，返回 `{"title":"设备手册","page_count":1,"sections":[{"heading_path":"巡检","page_num":1,"content":"正文"}]}`。`VLM_API_KEY` 用于 Bearer 认证。

## 3. 对话、Agent 流式 SSE 与人工确认（HITL）接口

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| `POST` | `/api/v1/sessions` | 创建对话会话（`title`、`kb_ids`） |
| `GET` | `/api/v1/sessions` | 列出当前用户的对话会话列表 |
| `GET` | `/api/v1/sessions/:sessionId` | 获取会话详情与历史消息列表 |
| `PUT` | `/api/v1/sessions/:sessionId` | 更新会话标题或绑定的 `kb_ids` |
| `DELETE` | `/api/v1/sessions/:sessionId` | 删除会话及消息 |
| `POST` | `/api/v1/sessions/:sessionId/chat/stream` | 发起 Agentic RAG 对话并返回 `text/event-stream` SSE 流；请求体：`{"query": "...", "kb_ids": [...], "enable_web_search": true, "max_steps": 8}` |
| `GET` | `/api/v1/agent/approvals` | 列出当前用户待处理与历史 HITL 审批请求 |
| `POST` | `/api/v1/agent/approvals/:approvalId/resolve` | 批准或拒绝高风险工具调用（请求体：`{"approved": true, "note": "..."}`），唤醒挂起中的 Agent |

首次发送问题后，系统用问题内容命名标题为空、`新对话` 或 `新会话` 的会话。自动标题合并连续空白并保留前 24 个字符。

### SSE 事件格式
每条事件采用标准 SSE 格式：`event: <type>\ndata: <json>\n\n`：
- `event: thinking` -> `{"iteration": 1, "content": "..."}`
- `event: tool_call` -> `{"iteration": 1, "call_id": "...", "tool_name": "search_knowledge", "args": {...}}`
- `event: tool_result` -> `{"iteration": 1, "call_id": "...", "tool_name": "search_knowledge", "success": true, "duration_ms": 42, "output": "...", "data": {...}}`
- `event: citation` -> `{"citations": [{"index": 1, "kb_id": "...", "kb_name": "...", "doc_id": "...", "doc_name": "...", "chunk_id": "...", "page_num": 1, "heading_path": "...", "start_offset": 0, "end_offset": 320, "snippet": "...", "score": 0.92}]}`
- `event: compaction` -> `{"round": 4, "tokens_before": 14200, "tokens_after": 3600, "messages_before": 18, "messages_after": 6, "summary": "..."}`
- `event: hitl_request` -> `{"approval_id": "...", "tool_name": "update_chunk_content", "args": {...}, "reason": "..."}`
- `event: hitl_resolved` -> `{"approval_id": "...", "approved": true, "note": "..."}`
- `event: answer_delta` -> `{"delta": "..."}`
- `event: done` -> `{"message_id": "...", "trace_id": "...", "citations": [...], "usage": {"prompt_tokens": 500, "completion_tokens": 200, "total_tokens": 700}}`
- `event: error` -> `{"message": "..."}`

表格引用的 `snippet` 包含只读查询、列名及前四条结果，或 `dataset` 的字段类型与前三条样例。摘要最多包含 400 个字符。

## 4. 跨会话长期记忆接口

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| `GET` | `/api/v1/memories` | 列出当前用户长期记忆条目（支持 `category`、`query` 筛选） |
| `POST` | `/api/v1/memories` | 手动新增长期记忆条目并自动生成向量 |
| `PUT` | `/api/v1/memories/:memoryId` | 编辑记忆内容与分类并重算向量 |
| `DELETE` | `/api/v1/memories/:memoryId` | 删除记忆条目 |
| `POST` | `/api/v1/sessions/:sessionId/extract-memories` | 手动触发该会话的异步长期记忆提炼任务 |

## 5. 内置 MCP Server 管理与协议端点

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| `POST` | `/api/v1/mcp/endpoints` | 创建 MCP 端点（返回一次性明文 `api_key`，数据库仅存哈希） |
| `GET` | `/api/v1/mcp/endpoints` | 列出当前租户 MCP 端点配置 |
| `PUT` | `/api/v1/mcp/endpoints/:endpointId` | 更新知识库授权范围、允许工具列表、每分钟限流与启用状态 |
| `DELETE` | `/api/v1/mcp/endpoints/:endpointId` | 删除 MCP 端点 |
| `POST/GET/DELETE` | `/mcp/:endpointId` | 标准 MCP Streamable HTTP 协议端点，携带 `Authorization: Bearer <mcp_api_key>` 或 `X-API-Key: <mcp_api_key>`；暴露 `search_knowledge`、`list_documents`、`read_document` |

## 6. 离线评测与全链路 Trace 接口

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| `POST` | `/api/v1/eval/datasets` | 创建或导入评测测试集（JSON 用例数组） |
| `GET` | `/api/v1/eval/datasets` | 列出评测测试集 |
| `DELETE` | `/api/v1/eval/datasets/:datasetId` | 删除评测测试集 |
| `POST` | `/api/v1/eval/datasets/:datasetId/run` | 运行离线评测（对比 `vector_only` 与 `hybrid_rerank` 的 Recall@K、MRR、NDCG 与平均耗时） |
| `GET` | `/api/v1/eval/runs` | 列出评测运行记录 |
| `GET` | `/api/v1/eval/runs/:runId` | 获取单次评测详细报告与逐用例命中对比 |
| `GET` | `/api/v1/traces` | 按 `session_id` 或时间倒序查询全链路追踪列表 |
| `GET` | `/api/v1/traces/:traceId` | 获取单次追踪完整详情与有序 `spans`（用于 Bad Case 回放） |
