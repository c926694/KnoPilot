# KnoPilot — 企业知识库与 Agentic RAG 平台

KnoPilot 是基于 **Go（Gin + pgx/v5）**、**PostgreSQL + pgvector**、**Redis**、**MinIO** 与 **React + TypeScript** 构建的企业级知识库与 Agentic RAG 平台，完整覆盖多租户权限隔离、多格式文档异步入库、父子分片、混合检索与重排、Go ReAct Agent Runtime、跨会话长期记忆、内置 Streamable HTTP MCP Server、RAG 离线评测以及全链路 Trace 回放。

## 系统架构

```mermaid
flowchart TB
    Web["Web 前端 (React + TypeScript · Apple Design)"]
    MCPClient["外部 AI 客户端 (Claude Desktop / Cursor)"]

    subgraph Server["Go 服务 (Gin + pgx/v5)"]
        API["REST API 与 SSE 流式推送"]
        Agent["Go Agent Runtime (ReAct 循环 / Compaction / HITL)"]
        Tools["Agent 工具集 (检索 / 跨页阅读 / 只读 SQLite / 联网 / 记忆)"]
        Retrieval["混合检索与重排引擎 (errgroup / RRF / Rerank / 父块扩展)"]
        MCP["内置 MCP Server (Streamable HTTP)"]
        EvalTrace["离线评测 (Recall@K / MRR / NDCG) 与全链路 Trace"]
    end

    subgraph Async["异步 Worker 池"]
        Ingest["文档解析、父子分片与向量化状态机"]
        MemExtract["跨会话长期记忆提炼 Worker"]
    end

    subgraph Infra["基础设施"]
        PG["PostgreSQL + pgvector (逻辑外键 / tsvector / HNSW)"]
        Redis["Redis (任务队列 / 限流 / HITL PubSub)"]
        MinIO["MinIO (原始文档对象存储)"]
    end

    Web -->|REST / SSE| API
    MCPClient -->|Streamable HTTP + API Key| MCP
    API --> Agent
    API --> Retrieval
    API --> EvalTrace
    Agent --> Tools
    Tools --> Retrieval
    MCP --> Retrieval
    API --> MinIO
    API --> Redis
    Redis --> Ingest
    Redis --> MemExtract
    Ingest --> PG
    Ingest --> MinIO
    MemExtract --> PG
    Retrieval --> PG
    EvalTrace --> PG
```

## 核心特性

1. **多租户、JWT 鉴权与检索级权限隔离**
   - 启动自动初始化默认工作空间 `default` 与管理员账号 `admin`（密码 `admin`），账号密码无格式限制。
   - 全库采用逻辑外键与分批 `WHERE id = ANY($1)` 查询，严禁物理外键与 SQL `JOIN`。
   - 所有分片同步绑定 `tenant_id`、`kb_id`、`visibility` 与 `owner_user_id`，向量与全文检索在 SQL 层面强制过滤。

2. **多格式文档解析与异步入库流水线**
   - 统一 `DocumentParser` 接口：内置 Markdown（`goldmark`）、HTML（`goquery`）、TXT、CSV/Excel（`excelize/v2`）、DOCX 解析，并提供外部 PDF / VLM HTTP 解析适配接口。
   - **结构感知父子分片（Parent-Child Chunking）**：保留章节标题层级、页码与 rune 级原文起止偏移；父分片存储完整语义段落，子分片生成向量用于高精度命中。
   - **Redis + Go Worker 状态机**：维护 `pending → parsing → chunking → embedding → ready / failed` 流转，支持 SHA256 哈希去重、覆盖重传清理旧分片、失败重试，以及界面分片在线修正触发增量向量与 `tsvector` 重算。

3. **混合检索、RRF 融合、Rerank 与精确引用溯源**
   - 使用 `errgroup` 并发执行 `pgvector` 向量语义检索与 PostgreSQL `tsvector` 全文关键词检索。
   - 按知识库权重执行 RRF 融合，调用外部 Rerank API 或内置特征重排器二次打分，回溯父分片并合并同文档相邻/重叠区间，生成带 `[1]`、`[2]` 编号、知识库名、文档名、页码与原文偏移的引用来源。

4. **Go Agent Runtime 核心引擎**
   - 完整 `Think → Act → Observe → Finalize` ReAct 多步循环：支持单步只读工具并发（`errgroup`）与修改类工具串行屏障、最大步数限制、流式空闲超时看门狗与连续重复调用拦截。
   - **工具注册表与容错**：统一 `Tool` 接口、JSON Schema 参数校验与宽松类型转换、`RepairJSON` 自动修复模型畸形 JSON、工具执行 Panic 捕获恢复、按 Unicode rune 数 70%/30% 头尾智能截断。
   - **上下文压缩（Compaction）**：接近窗口阈值时保留完整近期回合（不拆散工具调用与返回配对），将早期历史压缩为结构化摘要并持久化会话检查点。
   - **流式 SSE 与人工确认（HITL）**：流式推送 `thinking`、`tool_call`、`tool_result`、`citation`、`compaction`、`hitl_request`、`hitl_resolved`、`answer_delta`、`done`；高风险修改工具通过数据库持久化 + 内存等待 + Redis Pub/Sub 挂起等待前端确认后恢复。

5. **Agentic RAG 工具集、Shell 沙箱、多 Agent 协作编排与内置 MCP Server**
   - 知识与记忆工具：`search_knowledge`、`list_documents`、`read_document`、`analyze_table`（纯 Go `modernc.org/sqlite` 嵌入式只读 SQLite + 原生 Authorizer 拦截写操作）、`web_search`、`memory_search`，以及需 HITL 审批的 `update_chunk_content`、`save_memory`。
   - **Shell 沙箱（`internal/sandbox/`）**：按 `(tenant_id, session_id)` 隔离会话工作目录，结合 `os.OpenRoot` 防符号链接穿越、命令黑名单校验、最小安全环境变量剥离服务端密钥、独立进程组超时终止与执行审计；提供 `shell_exec`、`sandbox_ls`、`sandbox_write`、`sandbox_edit`、`sandbox_diff` 5 项工具与前端可视化沙箱抽屉。
   - **多 Agent 协作编排（`internal/agent/collaboration/`）**：主 Agent（`/root`）可异步派生最多 16 个子 Agent（组内并发上限 3、禁止嵌套派生、严格继承父会话知识库范围），支持双向信箱通信、多轮追问、超时等待与人工中止；提供 `spawn_agent`、`list_agents`、`send_message`、`followup_task`、`wait_agent`、`interrupt_agent` 6 项协作工具并实时通过 SSE 推送协作状态。
   - **Wiki 协同（`internal/wiki/`）**：每个知识库内置结构化 Wiki 空间，支持多级目录、`[[slug|title]]` 双向链接与反向链接图谱、乐观锁版本号防覆盖冲突（HTTP 409）、历史快照回滚、自动断链巡检（Lint）与协同问题单管理，配套 6 项 Wiki Agent 工具。
   - 跨会话长期记忆支持会话结束后通过 Redis 异步提炼向量化存储，并可在前端管理界面检索、编辑与删除。
   - 基于 `mark3labs/mcp-go` 暴露无状态 Streamable HTTP MCP 端点 `/mcp/:endpointId`，支持独立 API Key 哈希校验、知识库授权范围、工具白名单与 Redis 每分钟限流。

6. **离线评测基准集与全链路 Trace 回放**
   - 内置代表性企业语料（[testdata/enterprise/](testdata/enterprise)、[testdata/wiki/](testdata/wiki)、[testdata/formats/](testdata/formats)）与 12 题评测基准集（[enterprise_benchmark.json](testdata/eval/enterprise_benchmark.json)），支持前端与接口 `POST /api/v1/eval/datasets/seed-benchmark` 一键导入并对比“纯向量检索”与“混合检索 + Rerank”的 `Recall@K`、`MRR`、`NDCG` 与平均耗时。
   - 持久化记录对话级 `agent_traces` 与步骤级 `agent_trace_spans`（含每步耗时、Token 消耗、多路召回原始分数与 Rerank 前后名次变化），支持按 `session_id` 回放排查 Bad Case。

7. **极简翠绿工作台 Web 前端**
   - 采用 React + TypeScript + Vite，提供浅色 / 深色 / 跟随系统三态主题切换、左侧一体化可折叠导航与历史会话栏、`⌘K` 全局快捷搜索、居中欢迎页与悬浮圆角输入区、知识库卡片网格与在线检索测试面板，以及运行时模型状态展示。

## 快速启动

### 方式一：Docker Compose 一键启动全部 5 个容器

```bash
cp .env.example .env
docker compose up -d --build
```

该命令会自动构建并启动全部 5 个容器：`postgres`（PostgreSQL + pgvector）、`redis`、`minio`、`server`（Go 后端与内嵌异步 Worker，端口 `28080`）和 `web`（Nginx 托管前端与 API/SSE 反向代理，端口 `28173`）。

可在 `.env` 中配置外部 OpenAI 兼容 LLM（例如 DeepSeek `OPENAI_BASE_URL=https://api.deepseek.com/v1`、`OPENAI_CHAT_MODEL=deepseek-chat`、`OPENAI_API_KEY=...`）、Embedding、Rerank、VLM 或 Web Search 服务；留空时系统自动使用内置确定性引擎完整运行全链路功能。

### 方式二：宿主机本地开发模式

```bash
# 1. 仅启动 3 个基础依赖容器
make infra

# 2. 启动 Go 后端（默认端口 28080）
make server

# 3. 启动 Web 前端热更新（默认端口 28173）
cd web && npm ci && npm run dev
```

打开浏览器访问 `http://127.0.0.1:28173`，使用默认账号 `admin`、密码 `admin` 登录。

## 运行测试

```bash
# 运行全部单元与真实容器集成测试（含竞态检测）
go test -race -count=1 ./...

# 前端类型检查与生产构建
cd web && npm run build
```

## 设计文档

- [系统架构设计](docs/ARCHITECTURE.md)
- [数据库表结构说明](docs/SCHEMA.md)
- [HTTP / SSE / MCP 接口规范](docs/API_SPEC.md)
- [前端 Apple Design 视觉与交互规范](docs/FRONTEND_DESIGN.md)
