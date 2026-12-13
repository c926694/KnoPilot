# KnoPilot 系统架构设计文档

KnoPilot 是基于 Go 开发的企业级知识库与 Agentic RAG 平台，参考 `Tencent/WeKnora` 的核心 Agent 引擎与检索流水线设计。

## 1. 总体系统架构

```mermaid
flowchart TB
    Client["Web 前端 (React + TypeScript)"]
    MCPClient["外部 AI 客户端 (Cursor / Claude / IDE)"]

    subgraph Backend["Go 后端服务 (Gin + pgx/v5)"]
        API["HTTP API 层 (JWT 鉴权 / 租户上下文 / SSE)"]
        MCP["内置 MCP Server (Streamable HTTP)"]
        IngestSvc["文档解析与异步入库服务"]
        RetrievalSvc["混合检索与重排引擎"]
        AgentRuntime["Go Agent Runtime (ReAct 循环)"]
        MemorySvc["跨会话长期记忆服务"]
        EvalSvc["离线评测与全链路 Trace 服务"]
    end

    subgraph Worker["Go 异步 Worker 池"]
        DocWorker["文档入库 Worker"]
        MemWorker["长期记忆提炼 Worker"]
    end

    subgraph Storage["基础设施层"]
        PG["PostgreSQL + pgvector (业务表 / tsvector / 向量索引)"]
        Redis["Redis (任务队列 / 限流 / HITL PubSub)"]
        MinIO["MinIO (原始文档对象存储)"]
        SQLite["嵌入式只读 SQLite (CSV/Excel 数据分析)"]
    end

    subgraph External["外部模型与搜索服务 (支持配置与内置确定性引擎)"]
        LLM["OpenAI 兼容 Chat LLM"]
        Embed["Embedding 服务"]
        Rerank["Rerank 服务"]
        VLM["外部 PDF / VLM 解析服务"]
        WebSearch["外部 Web Search 服务"]
    end

    Client -->|REST / SSE| API
    MCPClient -->|Streamable HTTP + API Key| MCP
    API --> IngestSvc
    API --> RetrievalSvc
    API --> AgentRuntime
    API --> MemorySvc
    API --> EvalSvc
    MCP --> RetrievalSvc
    IngestSvc --> MinIO
    IngestSvc -->|投递任务| Redis
    Redis -->|消费任务| DocWorker
    Redis -->|消费任务| MemWorker
    DocWorker --> PG
    DocWorker --> MinIO
    DocWorker --> Embed
    DocWorker --> VLM
    RetrievalSvc --> PG
    RetrievalSvc --> Embed
    RetrievalSvc --> Rerank
    AgentRuntime --> LLM
    AgentRuntime --> RetrievalSvc
    AgentRuntime --> MemorySvc
    AgentRuntime --> SQLite
    AgentRuntime --> WebSearch
    AgentRuntime --> Redis
    MemorySvc --> PG
    EvalSvc --> PG
    EvalSvc --> RetrievalSvc
```

## 2. 目录结构规范

后端代码位于仓库根目录，前端代码位于 `web/` 目录：

```text
KnoPilot/
├── cmd/
│   ├── server/main.go               # HTTP API + Built-in MCP + 嵌入式 Worker 启动入口
│   └── worker/main.go               # 独立异步 Worker 启动入口
├── migrations/
│   └── 001_init.sql                 # PostgreSQL + pgvector 建表脚本（含完整中文业务注释）
├── internal/
│   ├── config/                      # 环境变量与服务配置加载
│   ├── model/                       # 业务实体结构体定义
│   ├── pkg/
│   │   ├── db/                      # pgxpool 初始化与迁移执行
│   │   ├── redis/                   # go-redis 客户端、限流器、任务队列封装
│   │   ├── storage/                 # MinIO 对象存储客户端封装
│   │   ├── auth/                    # JWT 签发校验与 bcrypt 密码哈希
│   │   └── textutil/                # UTF-8 字符截断、Token 估算与内容清洗
│   ├── repository/                  # 数据访问层（仅使用逻辑外键，严禁 SQL JOIN）
│   ├── llm/                         # OpenAI 兼容 Chat/Embedding/Rerank/VLM 客户端及内置确定性引擎
│   ├── parser/                      # DocumentParser 接口与多格式解析器
│   ├── chunker/                     # 结构感知切分与父子分片引擎
│   ├── retrieval/                   # 并发多路召回、RRF 融合、Rerank、父块扩展与引用编号
│   ├── worker/                      # Redis 异步入库 Worker 池与状态机、记忆提炼 Worker
│   ├── agent/                       # 核心 ReAct Agent Runtime（对标 WeKnora）
│   │   ├── engine.go                # ReAct 主循环、步数限制、重复调用拦截
│   │   ├── think.go                 # 流式 LLM 调用、空闲超时看门狗
│   │   ├── act.go                   # 并发/串行工具调度、errgroup、顺序屏障
│   │   ├── observe.go               # 上下文窗口预算管理、观察结果整理
│   │   ├── finalize.go              # 最终回答合成与引用校验
│   │   ├── prompts.go               # 系统提示词与引用约束构建
│   │   ├── compaction/              # 多轮对话上下文压缩器与切点计算
│   │   ├── hitl/                    # 人工确认 Broker（DB 持久化 + 内存等待 + Redis Pub/Sub）
│   │   └── tools/                   # ToolRegistry、JSON Repair、参数校验、截断与工具集
│   ├── event/                       # 请求级 SSE EventBus 与事件结构定义
│   ├── memory/                      # 跨会话长期记忆检索与异步提炼服务
│   ├── mcpserver/                   # 内置 Streamable HTTP MCP Server（mark3labs/mcp-go）
│   ├── eval/                        # 离线评测服务（Recall@K / MRR / NDCG / 模式对比）
│   ├── trace/                       # 全链路 Trace 记录与按会话 ID 回放服务
│   ├── service/                     # 领域业务编排服务
│   ├── handler/                     # Gin HTTP 路由处理器与 SSE 推送
│   └── middleware/                  # JWT 认证、租户注入、CORS、限流、MCP Endpoint 鉴权
├── web/                             # React + TypeScript + Vite 前端（Apple Design 风格）
├── docs/                            # 架构文档、表结构说明、接口规范、前端设计规范
├── docker-compose.yml               # PostgreSQL(pgvector) + Redis + MinIO 本地编排
└── go.mod
```

## 3. 核心模块设计

### 3.1 多租户、认证与权限隔离
- 默认初始化租户 `default`（名称“默认工作空间”）和默认管理员账号 `admin`、密码 `admin`。
- 账号与密码仅校验非空，对长度、字符集和复杂度不做任何限制（例如单个小写字母 `a` 作为账号和密码均合法）。
- JWT 载荷携带 `user_id`、`tenant_id`、`username`、`role`。所有业务接口从认证中间件注入 `tenant_id` 与 `user_id`。
- 知识库支持 `visibility`（`tenant` 工作空间可见 / `private` 仅创建者可见），所有文档分片索引的 `metadata` 与独立字段同步绑定 `tenant_id`、`kb_id`、`visibility`、`owner_user_id`。
- 每次向量检索与全文检索在 SQL `WHERE` 条件中强制注入 `tenant_id = $1 AND kb_id = ANY($2)` 及可见范围条件，阻断跨租户与越权召回。

### 3.2 文档解析、父子分片与异步入库状态机

```mermaid
stateDiagram-v2
    [*] --> pending: 上传文件至 MinIO 并写入任务队列
    pending --> parsing: Worker 领取任务
    parsing --> chunking: DocumentParser 输出结构化章节与页码块
    chunking --> embedding: 生成父分片与子分片
    embedding --> ready: 批量生成子分片向量与 tsvector 并入库
    parsing --> failed: 解析错误
    chunking --> failed: 切分错误
    embedding --> failed: 向量化错误
    failed --> pending: 手动触发失败重试
    ready --> pending: 文档重传清理旧分片重建索引
```

- **DocumentParser 接口**：统一输出 `ParsedDocument{Title, Sections[]}`，每个 Section 记录标题层级路径（`heading_path`）、页码（`page_num`）、正文内容与起止字符偏移（`start_offset`、`end_offset`）。
  - 内置解析器：Markdown（`goldmark`）、HTML（`goquery`）、TXT、CSV/Excel（`excelize/v2` 与标准库 `encoding/csv`）、DOCX（读取 OOXML `word/document.xml` 结构段落与标题样式）。
  - 外部解析适配接口：`ExternalVLMParser` 支持复杂 PDF 或扫描件对接外部文档解析 / VLM HTTP API，未配置外部服务时给出清晰失败原因或提取纯文本层。
- **父子分片（Parent-Child Chunking）**：
  - 按标题边界与知识库配置的 `parent_chunk_size` 生成父分片（存储完整语义段落、`heading_path`、`page_num`、`start_offset`、`end_offset`）。
  - 在每个父分片内部按知识库配置的 `chunk_size` 和 `chunk_overlap` 切分子分片，记录 `parent_chunk_id` 与原文起止偏移，仅为子分片生成向量用于高精度命中。
- **幂等更新与去重**：按 `tenant_id + kb_id + file_hash(SHA256)` 识别重复上传；支持 `reupload` 模式覆盖重传，清理旧父子分片并更新文档记录与状态为 `pending` 重新入队。
- **分片在线修正**：支持在前端修改任意分片文本内容，后端更新分片 `content`、`tsv` 并立即增量重算该分片的向量（若编辑的是父分片，可同步更新或按需触发子分片重算，编辑子分片直接重算该子分片向量与全文索引）。

### 3.3 混合检索、RRF 融合、Rerank 与引用溯源
- 使用 `golang.org/x/sync/errgroup` 并发执行两路检索：
  1. **向量语义检索**：基于 `pgvector` 余弦距离 `<=>` 检索 Top-N 子分片，严格过滤 `tenant_id`、`kb_id`、可见范围与 `chunk_type = 'child'`。
  2. **全文关键词检索**：基于 PostgreSQL `tsvector` + `ts_rank_cd`（结合中文分词/bigram 或 `simple` 词项匹配与子串兜底匹配）检索 Top-N 子分片。
- **RRF 融合**：`score_rrf(d) = w_vec / (k + rank_vec(d)) + w_fts / (k + rank_fts(d))`（默认 `k = 60`，`w_vec` 和 `w_fts` 读取知识库配置权重）。
- **Rerank 重排**：调用外部 Rerank API（兼容 BGE-Reranker / Cohere / Jina 格式）或内置多特征重排器对候选集二次打分，记录每个候选的重排前名次、重排后名次与得分，按 `score_threshold` 与 `top_k` 过滤。
- **父块扩展与重叠合并**：
  - 将命中的子分片按 `parent_chunk_id` 批量查询（不使用 JOIN，先收集 `parent_ids` 再 `WHERE id = ANY($1)`）回溯到父分片。
  - 按 `doc_id` 分组并按 `start_offset` 排序，对同一文档中相邻或偏移重叠的父分片执行区间合并去重，消除上下文碎片。
- **精确来源引用**：为注入模型上下文的每段知识分配连续编号 `[1]`、`[2]`...，结构体携带 `index`、`kb_id`、`kb_name`、`doc_id`、`doc_name`、`chunk_id`、`page_num`、`heading_path`、`start_offset`、`end_offset`、`snippet`、`score`。

### 3.4 Go Agent Runtime 核心引擎（参考 Tencent/WeKnora）

```mermaid
flowchart LR
    Start["接收用户消息与历史上下文"] --> Budget["Token 预算评估"]
    Budget -->|超过阈值| Compact["Compactor 压缩早期对话为结构化摘要"]
    Budget -->|未超阈值| Think
    Compact --> Think["Think: 流式调用 LLM (含空闲超时看门狗)"]
    Think --> CheckTC{"包含 ToolCalls?"}
    CheckTC -->|是| Guard["重复调用拦截与参数修复/校验"]
    Guard --> Act["Act: 并发执行只读工具 / 串行屏障执行高风险工具"]
    Act --> HITL{"需要人工确认?"}
    HITL -->|是| WaitHITL["持久化审批单 + 推送 hitl_request + Redis/Channel 挂起等待"]
    WaitHITL -->|批准| ExecTool["执行工具并写入结果"]
    WaitHITL -->|拒绝| RejectTool["返回用户拒绝结果给模型"]
    HITL -->|否| ExecTool
    ExecTool --> Observe["Observe: 字符截断(70%头+30%尾) + 写入 ToolMessage"]
    RejectTool --> Observe
    Observe --> LoopCheck{"步数 < MaxIterations?"}
    LoopCheck -->|是| Budget
    LoopCheck -->|否| Finalize["Finalize: 禁止工具调用合成带引用最终回答"]
    CheckTC -->|否| Done["推送 citation 与 done 事件并持久化 Trace"]
    Finalize --> Done
```

- **ToolRegistry**：
  - 统一 `Tool` 接口：`Name() string`、`Description() string`、`Parameters() json.RawMessage`、`ConcurrentSafe() bool`、`RequiresApproval() bool`、`Execute(ctx, args) (*ToolResult, error)`。
  - 首注册优先防覆盖；工具定义按名称排序保证 Prompt Cache 前缀一致。
  - 参数处理流水线：`RepairJSON`（修复非法反斜杠转义、尾随逗号、多余后缀字符、缺失括号并检测截断）→ `CastParams`（宽松类型转换，如字符串 `"10"` 转整数）→ `ValidateParams`（JSON Schema 必填字段与类型校验）→ `executeRecovered`（`defer recover()` 捕获 Panic 并转为结构化错误）→ `TruncateToolOutput`（按 Unicode rune 数保留前 70% + 后 30%）。
- **重复调用拦截**：记录每轮 `(tool_name, canonical_args)` 签名，连续重复调用同一工具与相同参数达到上限（默认 2 次）时拦截执行并向模型反馈提示改写策略或直接作答。
- **上下文压缩（Compaction）**：
  - 估算当前消息序列 Token 数，当超过 `MaxContextTokens - ReserveTokens` 时触发压缩。
  - `FindCutPoint` 从尾部反向保留 `KeepRecentTokens` 范围内的完整回合（不切碎 `assistant(tool_calls)` 与后续 `tool` 消息对）。
  - 将早期历史交给摘要器生成结构化摘要（涵盖用户目标、已确认事实、关键结论、未完成事项），保留系统提示词与近期消息，推送 `compaction` SSE 事件。
- **HITL 人工确认（Broker）**：
  - 针对高风险或修改类工具（如 `update_chunk_content` 修改知识库分片、`delete_memory` 删除长期记忆、或配置为需审批的工具），调用 `hitl.Broker.RequestApproval`：
    1. 将审批单持久化至 PostgreSQL `agent_approvals` 表（状态 `pending`）。
    2. 通过 SSE 向前端推送 `hitl_request` 事件（携带 `approval_id`、`tool_name`、`args`、`reason`）。
    3. 阻塞等待本地内存通知 channel、Redis Pub/Sub 唤醒信号或超时。
    4. 前端用户点击“批准”或“拒绝”调用 `POST /api/v1/agent/approvals/:id/resolve`，更新数据库状态并发布 Redis Pub/Sub，唤醒 Agent 继续执行或向模型报告被拒绝。
- **SSE 事件流协议**：
  - `thinking`：模型思考或阶段状态更新
  - `tool_call`：工具调用名称、参数与步骤序号
  - `tool_result`：工具执行状态、耗时、摘要输出与结构化数据
  - `citation`：命中的引用列表（供前端渲染角标与高亮抽屉）
  - `compaction`：上下文压缩事件（压缩前后 Token 与消息数）
  - `hitl_request`：人工确认弹窗请求
  - `hitl_resolved`：人工确认结果通知
  - `answer_delta`：流式回答正文增量
  - `done`：本轮完成事件（含 `message_id`、`trace_id`、`usage`、`citations`）
  - `error`：错误事件

### 3.5 Agentic RAG 工具集与长期记忆
1. `search_knowledge`：调用混合检索 + 重排引擎；支持 `query`、`mode`（`hybrid`/`semantic`/`keyword`）、`kb_ids`、`top_k`。召回结果不足或分数偏低时，系统提示与返回提示引导 Agent 改写查询词或切换模式发起二次检索。
2. `list_documents`：列出授权知识库内的文档目录、类型、页数、状态与摘要元信息，支持按标题关键词筛选。
3. `read_document`：按 `doc_id` 与页码范围（`start_page`、`end_page`）或分片邻域读取完整连续正文，解决常规分块丢失跨页上下文的问题。
4. `analyze_table`：针对上传的 CSV / Excel 文档，下载原始文件并导入会话专属只读嵌入式 SQLite 内存库（统一暴露视图/表名 `dataset`，支持展示表头列类型、样例行与执行只读 `SELECT` 聚合统计 SQL；严格拒绝 `INSERT`/`UPDATE`/`DELETE`/`DROP`/`PRAGMA`/`ATTACH` 等非只读语句）。
5. `web_search`：对接可配置的外部搜索接口（Tavily / Serper / DuckDuckGo 瞬时搜索适配），在知识库无依据或涉及外部最新信息时由 Agent 自主调用。
6. `memory_search`：检索当前租户下当前用户的长期记忆（向量 + 关键词混合召回）。会话结束后通过 Redis 异步队列触发记忆提炼 Worker，提取用户确认过的事实、偏好与工作习惯，去重合并后向量化写入 `user_memories`。
7. 高风险修改类工具（触发 HITL）：`update_chunk_content`（在线修正知识库分片错误内容）与 `save_memory`（写入或覆盖长期记忆条目），默认开启人工确认，方便完整演示与使用 HITL 审批流。

### 3.6 内置 MCP Server（Streamable HTTP）
- 使用 `github.com/mark3labs/mcp-go` 挂载于 `/mcp/:endpoint_id`（Streamable HTTP 无状态模式）。
- 每个端点配置独立 `api_key`（数据库存储哈希与前缀用于展示）、`allowed_kb_ids`（JSON 数组授权知识库范围）、`allowed_tools`（默认暴露 `search_knowledge`、`list_documents`、`read_document`）及 `rate_limit_per_minute`（Redis 滑动/固定窗口限流）。
- 通过 `WithToolFilter` 和 `WithToolHandlerMiddleware` 在工具列表与工具调用双层校验授权范围与限流。

### 3.7 离线评测与全链路 Trace 回放
- **离线评测**：
  - 支持通过接口或前端导入 JSON/CSV 测试集（每条用例含 `query`、`expected_answer`、`expected_doc_ids`、`expected_chunk_ids`）。
  - 批量运行并对比两种检索策略：`vector_only`（纯向量检索）与 `hybrid_rerank`（混合检索 + RRF + Rerank）。
  - 计算并持久化 `Recall@K`、`MRR`（Mean Reciprocal Rank）、`NDCG@K`、平均耗时（ms）及每条用例的详细命中明细。
- **全链路 Trace**：
  - 每次 Agent 对话持久化主记录 `agent_traces`（关联 `session_id`、`message_id`、总耗时、Prompt/Completion/Total Token、状态、最终回答）与步骤明细 `agent_trace_spans`（类型包含 `llm_think`、`tool_call`、`retrieval_detail`、`compaction`、`hitl`）。
  - 针对检索步骤完整记录：向量召回原始列表与分数、全文召回原始列表与分数、RRF 融合排名、Rerank 重排前后名次变化与分数。
  - 前端后台可按 `session_id` 或 `trace_id` 检索并逐步骤回放排查 Bad Case。

## 4. 工程开发铁律
1. 数据库严禁建立物理外键（`FOREIGN KEY`），所有关联使用逻辑外键；查询严禁使用 `JOIN`，采用先查 IDs 再批量 `WHERE id = ANY($1)` 查询并在内存组装。
2. 每次建表均附带完整业务字段中文注释与文档说明。
3. 禁止过度防御性编程：普通只读查询不包显式事务；不在持有数据库锁的事务内执行网络 IO；不滥用 `SELECT ... FOR UPDATE`。
4. 外部输入仅在 HTTP Handler 入口校验一次，内部 Service/Repository 直接使用强类型参数。
5. 所有 Service 方法中对内部辅助小函数的调用添加清晰中文注释说明业务逻辑。
6. 严禁使用 Mock 数据替代真实实现，所有测试面向真实 PostgreSQL、Redis、MinIO 与核心算法逻辑运行。
