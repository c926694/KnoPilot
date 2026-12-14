# KnoPilot 扩展模块设计规范（Shell 沙箱、多 Agent 协作编排、Wiki 协同与评测基准集）

## 1. 数据表迁移（`migrations/002_extensions.sql`）

全部新增 6 张表严格遵循逻辑外键设计（零 `FOREIGN KEY`、零 SQL `JOIN`），模型定义位于 `internal/model/extensions.go`：

- `sandbox_executions`：记录每个会话的命令执行与文件工具审计日志。
- `agent_collab_runs`：记录父会话派生的子 Agent 实例、角色、状态、迭代轮次、Token 消耗与结果摘要。
- `agent_collab_messages`：记录父子 Agent 之间的异步信箱消息（`/root` 与 `task_name` 之间投递）。
- `wiki_pages`：按知识库维护 Wiki 协同页面、层级目录（`folder_path`）、双向链接（`outbound_links`）、来源文档（`source_doc_ids`）与乐观锁版本号（`version`）。
- `wiki_revisions`：保存 Wiki 每次编辑的历史快照与变更说明，支持一键回滚。
- `wiki_issues`：记录人工标记与自动巡检（Lint）发现的断链、矛盾与待修订事项。

## 2. 模块一：Shell 沙箱（`internal/sandbox/`）

- **隔离边界**：每个 `(tenant_id, session_id)` 映射独立沙箱根目录（默认 `.scratch/sandboxes/<tenant>/<session>`，绝不使用 `/tmp`），所有路径经过清理、越界校验与符号链接检查。
- **安全执行策略**：
  - 拦截危险命令模式（`rm -rf /`、fork 炸弹、`mkfs`、`dd of=/dev/`、`shutdown`/`reboot`、后台驻留 `&`/`nohup`）与超长命令（> 8 KiB）。
  - 执行子进程时构造最小安全环境变量，剥离服务端密钥（`OPENAI_API_KEY`、`DATABASE_URL`、`JWT_SECRET`、`MINIO_SECRET_KEY` 等）。
  - 独立进程组（`Setpgid: true`）超时强制回收子进程树，`stdout`/`stderr` 分离做头尾截断。
- **5 项 Agent 工具**：`shell_exec`、`sandbox_ls`、`sandbox_write`、`sandbox_edit`、`sandbox_diff`。
- **HTTP 接口**：
  - `GET /api/v1/sessions/:sessionId/sandbox/files`
  - `GET /api/v1/sessions/:sessionId/sandbox/files/content?path=...`
  - `POST /api/v1/sessions/:sessionId/sandbox/exec`
  - `GET /api/v1/sessions/:sessionId/sandbox/executions`
  - `DELETE /api/v1/sessions/:sessionId/sandbox`

## 3. 模块二：多 Agent 协作编排（`internal/agent/collaboration/`）

- **编排约束**：单次父会话最多派生 16 个子 Agent，组内并发执行上限为 3 个（其余排队）；禁止嵌套派生（子 Agent 不能调用 `spawn_agent`）；子 Agent 严格继承父会话已授权的知识库范围。
- **状态流转**：`queued → running → succeeded / failed / interrupted`，支持双向异步消息与对已完成子 Agent 发起多轮追问（`followup_task`）。
- **6 项协作工具**：`spawn_agent`、`list_agents`、`send_message`、`followup_task`、`wait_agent`、`interrupt_agent`（子 Agent 仅暴露指向 `/root` 的 `send_message`）。
- **SSE 事件**：`agent_spawned`、`agent_status`、`agent_message`、`agent_completed`。
- **HTTP 接口**：
  - `GET /api/v1/sessions/:sessionId/agents`
  - `POST /api/v1/sessions/:sessionId/agents/:runId/interrupt`

## 4. 模块三：Wiki 协同（`internal/wiki/`）

- **核心能力**：层级目录树、`[[slug|title]]` 双向链接自动提取与反向链接（Backlinks）计算、乐观锁版本控制（更新传入 `expected_version`，冲突返回 `409 Conflict`）、历史版本快照与一键回滚、关系图谱接口、断链与质量巡检（Lint）及协同问题单管理。
- **6 项 Wiki 工具**：`wiki_list_pages`、`wiki_search`、`wiki_read_page`、`wiki_write_page`、`wiki_replace_text`、`wiki_flag_issue`。
- **HTTP 接口**：
  - `GET /api/v1/kbs/:kbId/wiki/pages`
  - `POST /api/v1/kbs/:kbId/wiki/pages`
  - `GET /api/v1/kbs/:kbId/wiki/pages/:slug`
  - `PUT /api/v1/kbs/:kbId/wiki/pages/:slug`
  - `DELETE /api/v1/kbs/:kbId/wiki/pages/:slug`
  - `GET /api/v1/kbs/:kbId/wiki/pages/:slug/revisions`
  - `POST /api/v1/kbs/:kbId/wiki/pages/:slug/rollback`
  - `GET /api/v1/kbs/:kbId/wiki/graph`
  - `POST /api/v1/kbs/:kbId/wiki/lint`
  - `GET /api/v1/kbs/:kbId/wiki/issues`
  - `POST /api/v1/kbs/:kbId/wiki/issues`
  - `PUT /api/v1/kbs/:kbId/wiki/issues/:issueId`

## 5. 代表性测试文档与离线评测基准集（`testdata/`）

- `testdata/enterprise/`：5 份企业文档语料（智能家居中控产品手册、Q1 产品规划会议纪要、员工报销与休假手册、售后知识库 POC 技术方案、常见问题 FAQ JSON）。
- `testdata/wiki/`：3 份跨文档关联推理与矛盾排查 Wiki 语料。
- `testdata/formats/`：Markdown、HTML、TXT、CSV 多格式解析语料。
- `testdata/eval/enterprise_benchmark.json`：12 题代表性企业知识库 RAG 离线评测基准集，配套接口 `POST /api/v1/eval/datasets/seed-benchmark` 支持一键导入企业语料与评测集。
