# KnoPilot 数据库表结构设计说明

本数据库基于 PostgreSQL 16 + `pgvector` 扩展构建。
严格遵循以下约束：
- **严禁物理外键**：所有跨表引用均采用逻辑外键字段（如 `tenant_id`、`user_id`、`kb_id`、`doc_id`、`parent_chunk_id`、`session_id`）。
- **严禁 SQL JOIN 查询**：数据访问层采用单表查询，关联数据先提取 ID 列表再执行批量 `WHERE id = ANY($1)` 查询并在内存中装配。
- **向量维度**：默认使用 `vector(384)`（兼顾内置确定性 384 维语义哈希向量与主流轻量模型，若配置外部高维模型自动通过归一化投影或重建表列适配 384 维标准检索空间，保证零配置开箱可用）。

---

## 1. `tenants`（租户 / 工作空间表）
用于实现企业级多租户隔离，每个租户拥有独立的知识库、文档、会话与模型配置。

| 字段名 | 类型 | 约束 | 业务说明 |
| --- | --- | --- | --- |
| `id` | `TEXT` | `PRIMARY KEY` | 租户唯一标识（UUID 或默认租户 `default`） |
| `name` | `TEXT` | `NOT NULL` | 租户/工作空间显示名称 |
| `model_config` | `JSONB` | `NOT NULL DEFAULT '{}'` | 租户级外部模型与搜索配置（LLM/Embedding/Rerank/VLM/WebSearch 的地址、密钥与模型名） |
| `created_at` | `TIMESTAMPTZ` | `NOT NULL DEFAULT NOW()` | 创建时间 |
| `updated_at` | `TIMESTAMPTZ` | `NOT NULL DEFAULT NOW()` | 更新时间 |

---

## 2. `users`（用户账号表）
存储租户下用户信息与密码哈希。账号与密码不做格式长度限制，默认初始化账号 `admin`（密码 `admin`）。

| 字段名 | 类型 | 约束 | 业务说明 |
| --- | --- | --- | --- |
| `id` | `TEXT` | `PRIMARY KEY` | 用户唯一标识 |
| `tenant_id` | `TEXT` | `NOT NULL` | 所属租户逻辑外键（关联 `tenants.id`） |
| `username` | `TEXT` | `NOT NULL` | 登录账号（同租户内唯一，无格式限制） |
| `password_hash` | `TEXT` | `NOT NULL` | bcrypt 加密后的密码哈希 |
| `role` | `TEXT` | `NOT NULL DEFAULT 'member'` | 用户角色：`admin`（管理员）或 `member`（普通成员） |
| `created_at` | `TIMESTAMPTZ` | `NOT NULL DEFAULT NOW()` | 注册时间 |
| `updated_at` | `TIMESTAMPTZ` | `NOT NULL DEFAULT NOW()` | 更新时间 |

唯一索引：`UNIQUE (tenant_id, username)`。

---

## 3. `knowledge_bases`（知识库配置表）
存储每个租户创建的知识库及其独立的分块参数、向量模型与混合检索权重配置。

| 字段名 | 类型 | 约束 | 业务说明 |
| --- | --- | --- | --- |
| `id` | `TEXT` | `PRIMARY KEY` | 知识库唯一标识 |
| `tenant_id` | `TEXT` | `NOT NULL` | 所属租户逻辑外键（关联 `tenants.id`） |
| `owner_user_id` | `TEXT` | `NOT NULL` | 创建者用户逻辑外键（关联 `users.id`） |
| `name` | `TEXT` | `NOT NULL` | 知识库名称 |
| `description` | `TEXT` | `NOT NULL DEFAULT ''` | 知识库业务描述 |
| `visibility` | `TEXT` | `NOT NULL DEFAULT 'tenant'` | 可见范围：`tenant`（租户内全员可见）或 `private`（仅创建者可见） |
| `parent_chunk_size` | `INT` | `NOT NULL DEFAULT 1200` | 父分片最大字符数（用于保留完整语义段落） |
| `chunk_size` | `INT` | `NOT NULL DEFAULT 400` | 子分片最大字符数（用于向量检索精准命中） |
| `chunk_overlap` | `INT` | `NOT NULL DEFAULT 80` | 子分片滑动重叠字符数 |
| `embedding_model` | `TEXT` | `NOT NULL DEFAULT 'local-hash-384'` | 该知识库使用的 Embedding 模型名称 |
| `vector_weight` | `DOUBLE PRECISION` | `NOT NULL DEFAULT 0.65` | 混合检索中向量召回权重 |
| `keyword_weight` | `DOUBLE PRECISION` | `NOT NULL DEFAULT 0.35` | 混合检索中全文关键词召回权重 |
| `rerank_enabled` | `BOOLEAN` | `NOT NULL DEFAULT TRUE` | 是否启用 Rerank 重排 |
| `rerank_top_k` | `INT` | `NOT NULL DEFAULT 6` | 重排后返回的最终 Top-K 数量 |
| `score_threshold` | `DOUBLE PRECISION` | `NOT NULL DEFAULT 0.05` | 重排后的最低相关性分数阈值 |
| `created_at` | `TIMESTAMPTZ` | `NOT NULL DEFAULT NOW()` | 创建时间 |
| `updated_at` | `TIMESTAMPTZ` | `NOT NULL DEFAULT NOW()` | 更新时间 |

---

## 4. `documents`（文档元信息与入库状态表）
管理上传到知识库的原始文档信息、对象存储路径、文件内容哈希与异步入库状态机。

| 字段名 | 类型 | 约束 | 业务说明 |
| --- | --- | --- | --- |
| `id` | `TEXT` | `PRIMARY KEY` | 文档唯一标识 |
| `tenant_id` | `TEXT` | `NOT NULL` | 所属租户逻辑外键 |
| `kb_id` | `TEXT` | `NOT NULL` | 所属知识库逻辑外键（关联 `knowledge_bases.id`） |
| `uploader_user_id` | `TEXT` | `NOT NULL` | 上传用户逻辑外键（关联 `users.id`） |
| `filename` | `TEXT` | `NOT NULL` | 原始文件名 |
| `file_ext` | `TEXT` | `NOT NULL` | 文件扩展名（如 `.md`、`.html`、`.txt`、`.csv`、`.xlsx`、`.docx`、`.pdf`） |
| `mime_type` | `TEXT` | `NOT NULL DEFAULT ''` | 文件 MIME 类型 |
| `file_size` | `BIGINT` | `NOT NULL DEFAULT 0` | 文件字节大小 |
| `file_hash` | `TEXT` | `NOT NULL` | 文件内容 SHA256 哈希，用于幂等去重与重传识别 |
| `storage_key` | `TEXT` | `NOT NULL` | MinIO 对象存储路径 Key |
| `status` | `TEXT` | `NOT NULL DEFAULT 'pending'` | 异步入库状态：`pending` / `parsing` / `chunking` / `embedding` / `ready` / `failed` |
| `error_message` | `TEXT` | `NOT NULL DEFAULT ''` | 失败时的错误详情 |
| `page_count` | `INT` | `NOT NULL DEFAULT 1` | 文档总页数 |
| `parent_chunk_count` | `INT` | `NOT NULL DEFAULT 0` | 已生成的父分片数量 |
| `child_chunk_count` | `INT` | `NOT NULL DEFAULT 0` | 已生成的子分片数量 |
| `summary` | `TEXT` | `NOT NULL DEFAULT ''` | 文档开头摘要（供 `list_documents` 工具返回） |
| `version` | `INT` | `NOT NULL DEFAULT 1` | 文档重传递增版本号 |
| `created_at` | `TIMESTAMPTZ` | `NOT NULL DEFAULT NOW()` | 上传时间 |
| `updated_at` | `TIMESTAMPTZ` | `NOT NULL DEFAULT NOW()` | 状态更新时间 |

索引：`(tenant_id, kb_id, file_hash)`、`UNIQUE (tenant_id, kb_id, file_hash)` 保证同知识库内同哈希文件幂等去重，重传时更新现有记录并重建分片。

---

## 5. `document_chunks`（父子分片、全文索引与向量索引表）
统一存储父分片（`chunk_type='parent'`）和子分片（`chunk_type='child'`），强制携带租户、知识库与可见范围字段实现检索级权限过滤。

| 字段名 | 类型 | 约束 | 业务说明 |
| --- | --- | --- | --- |
| `id` | `TEXT` | `PRIMARY KEY` | 分片唯一标识 |
| `tenant_id` | `TEXT` | `NOT NULL` | 所属租户逻辑外键（强制检索过滤） |
| `kb_id` | `TEXT` | `NOT NULL` | 所属知识库逻辑外键（强制检索过滤） |
| `doc_id` | `TEXT` | `NOT NULL` | 所属文档逻辑外键（关联 `documents.id`） |
| `parent_chunk_id` | `TEXT` | `NOT NULL DEFAULT ''` | 子分片指向的父分片逻辑外键（父分片为空字符串） |
| `chunk_type` | `TEXT` | `NOT NULL` | 分片层级类型：`parent`（父块）或 `child`（子块） |
| `chunk_index` | `INT` | `NOT NULL` | 分片在文档内的顺序序号 |
| `content` | `TEXT` | `NOT NULL` | 分片正文文本内容 |
| `heading_path` | `TEXT` | `NOT NULL DEFAULT ''` | 章节标题层级路径（例如 `# 第一章 > ## 1.2 架构设计`） |
| `page_num` | `INT` | `NOT NULL DEFAULT 1` | 所属原文页码（从 1 开始） |
| `start_offset` | `INT` | `NOT NULL DEFAULT 0` | 原文起始字符偏移（按 rune 计数） |
| `end_offset` | `INT` | `NOT NULL DEFAULT 0` | 原文结束字符偏移（按 rune 计数） |
| `visibility` | `TEXT` | `NOT NULL DEFAULT 'tenant'` | 检索级可见范围权限字段（同步自知识库配置） |
| `owner_user_id` | `TEXT` | `NOT NULL DEFAULT ''` | 知识库所有者用户 ID（私有知识库权限校验使用） |
| `metadata` | `JSONB` | `NOT NULL DEFAULT '{}'` | 扩展元数据（含 `tenant_id`、`kb_id`、`visibility`、`doc_name` 等） |
| `tsv` | `TSVECTOR` | | PostgreSQL 全文检索向量（用于关键词召回） |
| `embedding` | `vector(384)` | | pgvector 语义向量（子分片存储用于余弦相似度召回） |
| `token_count` | `INT` | `NOT NULL DEFAULT 0` | 估算 Token 数 |
| `created_at` | `TIMESTAMPTZ` | `NOT NULL DEFAULT NOW()` | 创建时间 |
| `updated_at` | `TIMESTAMPTZ` | `NOT NULL DEFAULT NOW()` | 在线编辑更新时间 |

索引：
- `idx_chunks_scope (tenant_id, kb_id, chunk_type)`
- `idx_chunks_doc (doc_id, chunk_type, chunk_index)`
- `idx_chunks_tsv GIN (tsv)`
- `idx_chunks_embedding HNSW (embedding vector_cosine_ops)`

---

## 6. `chat_sessions`（对话会话表）
管理用户的多轮对话会话及其绑定的知识库范围与上下文压缩检查点。

| 字段名 | 类型 | 约束 | 业务说明 |
| --- | --- | --- | --- |
| `id` | `TEXT` | `PRIMARY KEY` | 会话唯一标识 |
| `tenant_id` | `TEXT` | `NOT NULL` | 所属租户逻辑外键 |
| `user_id` | `TEXT` | `NOT NULL` | 所属用户逻辑外键 |
| `title` | `TEXT` | `NOT NULL DEFAULT '新对话'` | 会话标题 |
| `kb_ids` | `JSONB` | `NOT NULL DEFAULT '[]'` | 本会话授权检索的知识库 ID 数组 |
| `compaction_summary` | `TEXT` | `NOT NULL DEFAULT ''` | 最近一次上下文压缩生成的结构化摘要 |
| `compacted_until_msg_id` | `TEXT` | `NOT NULL DEFAULT ''` | 压缩摘要覆盖到的最后一条消息逻辑外键 |
| `created_at` | `TIMESTAMPTZ` | `NOT NULL DEFAULT NOW()` | 创建时间 |
| `updated_at` | `TIMESTAMPTZ` | `NOT NULL DEFAULT NOW()` | 最近活跃时间 |

---

## 7. `chat_messages`（对话消息记录表）
存储会话内的用户提问、助手回答、Agent 推理步骤快照与引用来源数据。

| 字段名 | 类型 | 约束 | 业务说明 |
| --- | --- | --- | --- |
| `id` | `TEXT` | `PRIMARY KEY` | 消息唯一标识 |
| `tenant_id` | `TEXT` | `NOT NULL` | 所属租户逻辑外键 |
| `session_id` | `TEXT` | `NOT NULL` | 所属会话逻辑外键（关联 `chat_sessions.id`） |
| `role` | `TEXT` | `NOT NULL` | 消息角色：`user` / `assistant` / `system` |
| `content` | `TEXT` | `NOT NULL` | 消息正文内容 |
| `citations` | `JSONB` | `NOT NULL DEFAULT '[]'` | 本条回答附带的引用来源数组（编号、文档名、页码、原文摘录） |
| `agent_steps` | `JSONB` | `NOT NULL DEFAULT '[]'` | Agent 推理步骤摘要（思考、工具调用、工具返回、压缩事件） |
| `trace_id` | `TEXT` | `NOT NULL DEFAULT ''` | 关联的全链路追踪逻辑外键（关联 `agent_traces.id`） |
| `prompt_tokens` | `INT` | `NOT NULL DEFAULT 0` | 本轮输入 Token 数 |
| `completion_tokens` | `INT` | `NOT NULL DEFAULT 0` | 本轮输出 Token 数 |
| `created_at` | `TIMESTAMPTZ` | `NOT NULL DEFAULT NOW()` | 创建时间 |

---

## 8. `agent_approvals`（HITL 人工确认审批单表）
持久化高风险或修改类工具调用的挂起审批状态，支持跨实例恢复与审计。

| 字段名 | 类型 | 约束 | 业务说明 |
| --- | --- | --- | --- |
| `id` | `TEXT` | `PRIMARY KEY` | 审批单唯一标识 |
| `tenant_id` | `TEXT` | `NOT NULL` | 所属租户逻辑外键 |
| `user_id` | `TEXT` | `NOT NULL` | 发起会话的用户逻辑外键 |
| `session_id` | `TEXT` | `NOT NULL` | 所属会话逻辑外键 |
| `trace_id` | `TEXT` | `NOT NULL DEFAULT ''` | 关联追踪逻辑外键 |
| `tool_name` | `TEXT` | `NOT NULL` | 待确认执行的工具名称 |
| `tool_args` | `JSONB` | `NOT NULL DEFAULT '{}'` | 待确认执行的工具入参 |
| `reason` | `TEXT` | `NOT NULL DEFAULT ''` | 触发人工确认的风险说明 |
| `status` | `TEXT` | `NOT NULL DEFAULT 'pending'` | 审批状态：`pending` / `approved` / `rejected` / `expired` |
| `decision_note` | `TEXT` | `NOT NULL DEFAULT ''` | 用户审批附言 |
| `resolved_by` | `TEXT` | `NOT NULL DEFAULT ''` | 审批处理人用户逻辑外键 |
| `resolved_at` | `TIMESTAMPTZ` | | 审批完成时间 |
| `created_at` | `TIMESTAMPTZ` | `NOT NULL DEFAULT NOW()` | 创建时间 |

---

## 9. `user_memories`（跨会话长期记忆表）
存储自动提炼或用户手动维护的个人偏好、事实与工作习惯，支持向量召回与管理界面增删改查。

| 字段名 | 类型 | 约束 | 业务说明 |
| --- | --- | --- | --- |
| `id` | `TEXT` | `PRIMARY KEY` | 记忆条目唯一标识 |
| `tenant_id` | `TEXT` | `NOT NULL` | 所属租户逻辑外键 |
| `user_id` | `TEXT` | `NOT NULL` | 所属用户逻辑外键 |
| `category` | `TEXT` | `NOT NULL DEFAULT 'fact'` | 记忆分类：`preference`（偏好）/ `fact`（事实）/ `profile`（个人画像）/ `habit`（习惯） |
| `topic` | `TEXT` | `NOT NULL DEFAULT ''` | 记忆主题短标题 |
| `content` | `TEXT` | `NOT NULL` | 记忆正文内容 |
| `source_session_id` | `TEXT` | `NOT NULL DEFAULT ''` | 提炼来源会话逻辑外键 |
| `confirmed` | `BOOLEAN` | `NOT NULL DEFAULT TRUE` | 是否已确认生效 |
| `embedding` | `vector(384)` | | 记忆内容的 384 维向量 |
| `tsv` | `TSVECTOR` | | 记忆全文检索向量 |
| `created_at` | `TIMESTAMPTZ` | `NOT NULL DEFAULT NOW()` | 创建时间 |
| `updated_at` | `TIMESTAMPTZ` | `NOT NULL DEFAULT NOW()` | 更新时间 |

---

## 10. `mcp_endpoints`（内置 MCP Server 端点配置表）
管理对外暴露的 Streamable HTTP MCP 端点、独立 API Key、知识库授权范围与每分钟限流策略。

| 字段名 | 类型 | 约束 | 业务说明 |
| --- | --- | --- | --- |
| `id` | `TEXT` | `PRIMARY KEY` | MCP 端点唯一标识（挂载路径 `/mcp/:endpoint_id`） |
| `tenant_id` | `TEXT` | `NOT NULL` | 所属租户逻辑外键 |
| `owner_user_id` | `TEXT` | `NOT NULL` | 创建者用户逻辑外键 |
| `name` | `TEXT` | `NOT NULL` | 端点显示名称 |
| `api_key_hash` | `TEXT` | `NOT NULL` | API Key 的 SHA256 哈希值 |
| `api_key_prefix` | `TEXT` | `NOT NULL` | API Key 前缀脱敏展示（如 `kp_mcp_a1b2...`） |
| `allowed_kb_ids` | `JSONB` | `NOT NULL DEFAULT '[]'` | 授权访问的知识库 ID 列表 |
| `allowed_tools` | `JSONB` | `NOT NULL DEFAULT '["search_knowledge","list_documents","read_document"]'` | 允许调用的 MCP 工具白名单 |
| `rate_limit_per_minute` | `INT` | `NOT NULL DEFAULT 60` | 每分钟允许的最大请求次数 |
| `enabled` | `BOOLEAN` | `NOT NULL DEFAULT TRUE` | 是否启用该端点 |
| `last_used_at` | `TIMESTAMPTZ` | | 最近调用时间 |
| `created_at` | `TIMESTAMPTZ` | `NOT NULL DEFAULT NOW()` | 创建时间 |
| `updated_at` | `TIMESTAMPTZ` | `NOT NULL DEFAULT NOW()` | 更新时间 |

---

## 11. `eval_datasets` 与 `eval_runs`（RAG 离线评测集与评测报告表）

### `eval_datasets`（离线评测测试集表）
| 字段名 | 类型 | 约束 | 业务说明 |
| --- | --- | --- | --- |
| `id` | `TEXT` | `PRIMARY KEY` | 评测集唯一标识 |
| `tenant_id` | `TEXT` | `NOT NULL` | 所属租户逻辑外键 |
| `kb_id` | `TEXT` | `NOT NULL` | 目标评测知识库逻辑外键 |
| `name` | `TEXT` | `NOT NULL` | 评测集名称 |
| `description` | `TEXT` | `NOT NULL DEFAULT ''` | 评测集说明 |
| `cases` | `JSONB` | `NOT NULL DEFAULT '[]'` | 评测用例列表（每项含 `id`、`query`、`expected_answer`、`expected_doc_ids`、`expected_chunk_ids`） |
| `created_by` | `TEXT` | `NOT NULL` | 创建者用户逻辑外键 |
| `created_at` | `TIMESTAMPTZ` | `NOT NULL DEFAULT NOW()` | 创建时间 |
| `updated_at` | `TIMESTAMPTZ` | `NOT NULL DEFAULT NOW()` | 更新时间 |

### `eval_runs`（离线评测执行记录表）
| 字段名 | 类型 | 约束 | 业务说明 |
| --- | --- | --- | --- |
| `id` | `TEXT` | `PRIMARY KEY` | 评测运行记录唯一标识 |
| `tenant_id` | `TEXT` | `NOT NULL` | 所属租户逻辑外键 |
| `dataset_id` | `TEXT` | `NOT NULL` | 关联评测集逻辑外键（关联 `eval_datasets.id`） |
| `kb_id` | `TEXT` | `NOT NULL` | 目标评测知识库逻辑外键 |
| `top_k` | `INT` | `NOT NULL DEFAULT 5` | 评测使用的 Top-K 参数 |
| `status` | `TEXT` | `NOT NULL DEFAULT 'running'` | 执行状态：`running` / `completed` / `failed` |
| `vector_metrics` | `JSONB` | `NOT NULL DEFAULT '{}'` | 纯向量检索指标汇总（`recall_at_k`、`mrr`、`ndcg`、`avg_latency_ms`） |
| `hybrid_metrics` | `JSONB` | `NOT NULL DEFAULT '{}'` | 混合检索 + Rerank 指标汇总（`recall_at_k`、`mrr`、`ndcg`、`avg_latency_ms`） |
| `case_results` | `JSONB` | `NOT NULL DEFAULT '[]'` | 每条用例在两种策略下的命中详情、排名、指标与耗时对比 |
| `created_by` | `TEXT` | `NOT NULL` | 执行者用户逻辑外键 |
| `created_at` | `TIMESTAMPTZ` | `NOT NULL DEFAULT NOW()` | 开始时间 |
| `completed_at` | `TIMESTAMPTZ` | | 完成时间 |

---

## 12. `agent_traces` 与 `agent_trace_spans`（全链路追踪与 Bad Case 回放表）

### `agent_traces`（对话级追踪主表）
| 字段名 | 类型 | 约束 | 业务说明 |
| --- | --- | --- | --- |
| `id` | `TEXT` | `PRIMARY KEY` | 追踪记录唯一标识 |
| `tenant_id` | `TEXT` | `NOT NULL` | 所属租户逻辑外键 |
| `user_id` | `TEXT` | `NOT NULL` | 发起用户逻辑外键 |
| `session_id` | `TEXT` | `NOT NULL` | 所属会话逻辑外键 |
| `message_id` | `TEXT` | `NOT NULL DEFAULT ''` | 对应助手消息逻辑外键 |
| `query` | `TEXT` | `NOT NULL` | 用户原始提问 |
| `final_answer` | `TEXT` | `NOT NULL DEFAULT ''` | 最终生成的回答 |
| `status` | `TEXT` | `NOT NULL DEFAULT 'running'` | 执行状态：`running` / `completed` / `failed` / `cancelled` |
| `error_message` | `TEXT` | `NOT NULL DEFAULT ''` | 失败错误信息 |
| `step_count` | `INT` | `NOT NULL DEFAULT 0` | 总 ReAct 迭代步数 |
| `prompt_tokens` | `INT` | `NOT NULL DEFAULT 0` | 累计输入 Token 数 |
| `completion_tokens` | `INT` | `NOT NULL DEFAULT 0` | 累计输出 Token 数 |
| `total_tokens` | `INT` | `NOT NULL DEFAULT 0` | 累计总 Token 数 |
| `duration_ms` | `BIGINT` | `NOT NULL DEFAULT 0` | 全链路总耗时（毫秒） |
| `created_at` | `TIMESTAMPTZ` | `NOT NULL DEFAULT NOW()` | 开始时间 |

### `agent_trace_spans`（步骤级追踪明细表）
| 字段名 | 类型 | 约束 | 业务说明 |
| --- | --- | --- | --- |
| `id` | `TEXT` | `PRIMARY KEY` | Span 唯一标识 |
| `tenant_id` | `TEXT` | `NOT NULL` | 所属租户逻辑外键 |
| `trace_id` | `TEXT` | `NOT NULL` | 所属追踪主表逻辑外键（关联 `agent_traces.id`） |
| `session_id` | `TEXT` | `NOT NULL` | 所属会话逻辑外键（便于按会话 ID 直接查询回放） |
| `seq` | `INT` | `NOT NULL` | 步骤顺序编号 |
| `iteration` | `INT` | `NOT NULL DEFAULT 0` | 所属 ReAct 轮次 |
| `span_type` | `TEXT` | `NOT NULL` | 步骤类型：`llm_think` / `tool_call` / `retrieval` / `compaction` / `hitl` / `finalize` |
| `name` | `TEXT` | `NOT NULL` | 步骤或工具名称 |
| `input_data` | `JSONB` | `NOT NULL DEFAULT '{}'` | 入参详情（工具参数、检索查询词等） |
| `output_data` | `JSONB` | `NOT NULL DEFAULT '{}'` | 出参详情（工具返回、多路召回原始分数、重排前后名次变化等） |
| `prompt_tokens` | `INT` | `NOT NULL DEFAULT 0` | 本步输入 Token 数 |
| `completion_tokens` | `INT` | `NOT NULL DEFAULT 0` | 本步输出 Token 数 |
| `duration_ms` | `BIGINT` | `NOT NULL DEFAULT 0` | 本步耗时（毫秒） |
| `status` | `TEXT` | `NOT NULL DEFAULT 'ok'` | 本步状态：`ok` / `error` / `blocked` |
| `error_message` | `TEXT` | `NOT NULL DEFAULT ''` | 本步错误信息 |
| `created_at` | `TIMESTAMPTZ` | `NOT NULL DEFAULT NOW()` | 创建时间 |
