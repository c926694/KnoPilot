-- 15. Shell 沙箱执行审计表：记录每次沙箱命令与文件工具调用
CREATE TABLE IF NOT EXISTS sandbox_executions (
    id              TEXT PRIMARY KEY,
    tenant_id       TEXT NOT NULL,
    user_id         TEXT NOT NULL,
    session_id      TEXT NOT NULL,
    tool_name       TEXT NOT NULL,
    command         TEXT NOT NULL DEFAULT '',
    work_dir        TEXT NOT NULL DEFAULT '.',
    target_path     TEXT NOT NULL DEFAULT '',
    exit_code       INTEGER NOT NULL DEFAULT 0,
    stdout_preview  TEXT NOT NULL DEFAULT '',
    stderr_preview  TEXT NOT NULL DEFAULT '',
    duration_ms     BIGINT NOT NULL DEFAULT 0,
    status          TEXT NOT NULL DEFAULT 'ok',
    error_message   TEXT NOT NULL DEFAULT '',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_sandbox_exec_session ON sandbox_executions (tenant_id, session_id, created_at DESC);

COMMENT ON TABLE sandbox_executions IS 'Shell 沙箱执行与文件操作审计表';
COMMENT ON COLUMN sandbox_executions.id IS '审计记录唯一标识';
COMMENT ON COLUMN sandbox_executions.tenant_id IS '逻辑外键，关联租户 tenants.id';
COMMENT ON COLUMN sandbox_executions.user_id IS '逻辑外键，关联操作用户 users.id';
COMMENT ON COLUMN sandbox_executions.session_id IS '逻辑外键，关联所属会话 chat_sessions.id';
COMMENT ON COLUMN sandbox_executions.tool_name IS '调用的沙箱工具名称（shell_exec/sandbox_ls/sandbox_write/sandbox_edit/sandbox_diff）';
COMMENT ON COLUMN sandbox_executions.command IS '执行的命令行内容';
COMMENT ON COLUMN sandbox_executions.work_dir IS '沙箱内相对工作目录';
COMMENT ON COLUMN sandbox_executions.target_path IS '操作的沙箱内目标文件路径';
COMMENT ON COLUMN sandbox_executions.exit_code IS '子进程退出码';
COMMENT ON COLUMN sandbox_executions.stdout_preview IS '标准输出内容摘要';
COMMENT ON COLUMN sandbox_executions.stderr_preview IS '标准错误内容摘要';
COMMENT ON COLUMN sandbox_executions.duration_ms IS '执行耗时（毫秒）';
COMMENT ON COLUMN sandbox_executions.status IS '执行状态：ok、blocked、timeout、error';
COMMENT ON COLUMN sandbox_executions.error_message IS '失败或安全策略拦截原因说明';
COMMENT ON COLUMN sandbox_executions.created_at IS '记录创建时间';

-- 16. 多 Agent 协作子任务运行表：记录父会话派生的子 Agent 实例与状态
CREATE TABLE IF NOT EXISTS agent_collab_runs (
    id                TEXT PRIMARY KEY,
    tenant_id         TEXT NOT NULL,
    user_id           TEXT NOT NULL,
    parent_session_id TEXT NOT NULL,
    parent_trace_id   TEXT NOT NULL DEFAULT '',
    group_id          TEXT NOT NULL,
    task_name         TEXT NOT NULL,
    role              TEXT NOT NULL DEFAULT '',
    prompt            TEXT NOT NULL,
    kb_ids            JSONB NOT NULL DEFAULT '[]'::jsonb,
    status            TEXT NOT NULL DEFAULT 'queued',
    result_summary    TEXT NOT NULL DEFAULT '',
    error_message     TEXT NOT NULL DEFAULT '',
    iterations        INTEGER NOT NULL DEFAULT 0,
    prompt_tokens     INTEGER NOT NULL DEFAULT 0,
    completion_tokens INTEGER NOT NULL DEFAULT 0,
    duration_ms       BIGINT NOT NULL DEFAULT 0,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_collab_runs_session ON agent_collab_runs (tenant_id, parent_session_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_collab_runs_group ON agent_collab_runs (tenant_id, group_id, task_name);

COMMENT ON TABLE agent_collab_runs IS '多 Agent 协作子任务实例与状态表';
COMMENT ON COLUMN agent_collab_runs.id IS '子任务运行记录唯一标识';
COMMENT ON COLUMN agent_collab_runs.tenant_id IS '逻辑外键，关联租户 tenants.id';
COMMENT ON COLUMN agent_collab_runs.user_id IS '逻辑外键，关联发起用户 users.id';
COMMENT ON COLUMN agent_collab_runs.parent_session_id IS '逻辑外键，关联父对话会话 chat_sessions.id';
COMMENT ON COLUMN agent_collab_runs.parent_trace_id IS '逻辑外键，关联父追踪记录 agent_traces.id';
COMMENT ON COLUMN agent_collab_runs.group_id IS '同一次多 Agent 协作编排的分组编号';
COMMENT ON COLUMN agent_collab_runs.task_name IS '子 Agent 在当前分组内的唯一短名称';
COMMENT ON COLUMN agent_collab_runs.role IS '子 Agent 承担的角色与职责定位';
COMMENT ON COLUMN agent_collab_runs.prompt IS '派发给子 Agent 的任务指令内容';
COMMENT ON COLUMN agent_collab_runs.kb_ids IS '继承自父会话的授权知识库 ID 列表';
COMMENT ON COLUMN agent_collab_runs.status IS '执行状态：queued、running、succeeded、failed、interrupted';
COMMENT ON COLUMN agent_collab_runs.result_summary IS '子 Agent 执行完成后的结果摘要';
COMMENT ON COLUMN agent_collab_runs.error_message IS '执行失败或人工中止的原因说明';
COMMENT ON COLUMN agent_collab_runs.iterations IS '子 Agent 推理循环迭代轮次';
COMMENT ON COLUMN agent_collab_runs.prompt_tokens IS '子 Agent 累计输入 Token 数';
COMMENT ON COLUMN agent_collab_runs.completion_tokens IS '子 Agent 累计输出 Token 数';
COMMENT ON COLUMN agent_collab_runs.duration_ms IS '子 Agent 总执行耗时（毫秒）';
COMMENT ON COLUMN agent_collab_runs.created_at IS '子任务创建时间';
COMMENT ON COLUMN agent_collab_runs.updated_at IS '子任务最后更新时间';

-- 17. 多 Agent 协作信箱消息表：记录父子 Agent 之间的异步消息传递
CREATE TABLE IF NOT EXISTS agent_collab_messages (
    id                TEXT PRIMARY KEY,
    tenant_id         TEXT NOT NULL,
    parent_session_id TEXT NOT NULL,
    group_id          TEXT NOT NULL,
    from_member       TEXT NOT NULL,
    to_member         TEXT NOT NULL,
    content           TEXT NOT NULL,
    consumed          BOOLEAN NOT NULL DEFAULT FALSE,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_collab_messages_group ON agent_collab_messages (tenant_id, group_id, created_at ASC);

COMMENT ON TABLE agent_collab_messages IS '多 Agent 协作父子信箱消息表';
COMMENT ON COLUMN agent_collab_messages.id IS '协作消息唯一标识';
COMMENT ON COLUMN agent_collab_messages.tenant_id IS '逻辑外键，关联租户 tenants.id';
COMMENT ON COLUMN agent_collab_messages.parent_session_id IS '逻辑外键，关联父对话会话 chat_sessions.id';
COMMENT ON COLUMN agent_collab_messages.group_id IS '所属多 Agent 协作分组标识';
COMMENT ON COLUMN agent_collab_messages.from_member IS '消息发送方标识，/root 表示主 Agent';
COMMENT ON COLUMN agent_collab_messages.to_member IS '消息接收方标识，/root 表示主 Agent';
COMMENT ON COLUMN agent_collab_messages.content IS '协作消息正文内容';
COMMENT ON COLUMN agent_collab_messages.consumed IS '标记该条消息是否已被接收方消费';
COMMENT ON COLUMN agent_collab_messages.created_at IS '消息发送时间';

-- 18. Wiki 协同页面表：按知识库维护结构化 Wiki 目录、正文与双向链接
CREATE TABLE IF NOT EXISTS wiki_pages (
    id              TEXT PRIMARY KEY,
    tenant_id       TEXT NOT NULL,
    kb_id           TEXT NOT NULL,
    slug            TEXT NOT NULL,
    title           TEXT NOT NULL,
    page_type       TEXT NOT NULL DEFAULT 'concept',
    folder_path     TEXT NOT NULL DEFAULT '',
    status          TEXT NOT NULL DEFAULT 'published',
    summary         TEXT NOT NULL DEFAULT '',
    content         TEXT NOT NULL DEFAULT '',
    source_doc_ids  JSONB NOT NULL DEFAULT '[]'::jsonb,
    outbound_links  JSONB NOT NULL DEFAULT '[]'::jsonb,
    version         INTEGER NOT NULL DEFAULT 1,
    created_by      TEXT NOT NULL,
    updated_by      TEXT NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (tenant_id, kb_id, slug)
);
CREATE INDEX IF NOT EXISTS idx_wiki_pages_kb ON wiki_pages (tenant_id, kb_id, folder_path, updated_at DESC);

COMMENT ON TABLE wiki_pages IS '知识库 Wiki 协同页面表';
COMMENT ON COLUMN wiki_pages.id IS 'Wiki 页面唯一标识';
COMMENT ON COLUMN wiki_pages.tenant_id IS '逻辑外键，关联租户 tenants.id';
COMMENT ON COLUMN wiki_pages.kb_id IS '逻辑外键，关联所属知识库 knowledge_bases.id';
COMMENT ON COLUMN wiki_pages.slug IS '同一知识库内唯一的页面路径短标识';
COMMENT ON COLUMN wiki_pages.title IS 'Wiki 页面标题';
COMMENT ON COLUMN wiki_pages.page_type IS '页面分类：summary、entity、concept、synthesis、comparison、index';
COMMENT ON COLUMN wiki_pages.folder_path IS '层级目录路径，例如 产品/硬件';
COMMENT ON COLUMN wiki_pages.status IS '发布状态：draft 或 published';
COMMENT ON COLUMN wiki_pages.summary IS '页面内容摘要';
COMMENT ON COLUMN wiki_pages.content IS 'Markdown 正文内容，支持 [[slug|title]] 双向链接';
COMMENT ON COLUMN wiki_pages.source_doc_ids IS '逻辑外键数组，关联来源文档 documents.id';
COMMENT ON COLUMN wiki_pages.outbound_links IS '从正文 [[slug]] 语法提取的出站页面 slug 列表';
COMMENT ON COLUMN wiki_pages.version IS '乐观锁版本号，每次保存自增 1 以防止协同覆盖';
COMMENT ON COLUMN wiki_pages.created_by IS '逻辑外键，关联创建人 users.id';
COMMENT ON COLUMN wiki_pages.updated_by IS '逻辑外键，关联最后编辑人 users.id';
COMMENT ON COLUMN wiki_pages.created_at IS '页面创建时间';
COMMENT ON COLUMN wiki_pages.updated_at IS '页面最后更新时间';

-- 19. Wiki 页面版本历史表：保存每次协同编辑的历史快照支持回滚
CREATE TABLE IF NOT EXISTS wiki_revisions (
    id              TEXT PRIMARY KEY,
    tenant_id       TEXT NOT NULL,
    kb_id           TEXT NOT NULL,
    page_id         TEXT NOT NULL,
    version         INTEGER NOT NULL,
    title           TEXT NOT NULL,
    content         TEXT NOT NULL,
    change_summary  TEXT NOT NULL DEFAULT '',
    editor_id       TEXT NOT NULL,
    editor_name     TEXT NOT NULL DEFAULT '',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_wiki_revisions_page ON wiki_revisions (tenant_id, page_id, version DESC);

COMMENT ON TABLE wiki_revisions IS 'Wiki 协同页面版本历史快照表';
COMMENT ON COLUMN wiki_revisions.id IS '版本快照唯一标识';
COMMENT ON COLUMN wiki_revisions.tenant_id IS '逻辑外键，关联租户 tenants.id';
COMMENT ON COLUMN wiki_revisions.kb_id IS '逻辑外键，关联所属知识库 knowledge_bases.id';
COMMENT ON COLUMN wiki_revisions.page_id IS '逻辑外键，关联页面 wiki_pages.id';
COMMENT ON COLUMN wiki_revisions.version IS '历史快照对应的页面版本号';
COMMENT ON COLUMN wiki_revisions.title IS '该版本的标题快照';
COMMENT ON COLUMN wiki_revisions.content IS '该版本的正文快照';
COMMENT ON COLUMN wiki_revisions.change_summary IS '本次变更说明';
COMMENT ON COLUMN wiki_revisions.editor_id IS '逻辑外键，关联编辑人 users.id';
COMMENT ON COLUMN wiki_revisions.editor_name IS '编辑人名称快照';
COMMENT ON COLUMN wiki_revisions.created_at IS '快照生成时间';

-- 20. Wiki 协同问题与巡检表：记录断链、矛盾与待修订事项
CREATE TABLE IF NOT EXISTS wiki_issues (
    id              TEXT PRIMARY KEY,
    tenant_id       TEXT NOT NULL,
    kb_id           TEXT NOT NULL,
    page_id         TEXT NOT NULL DEFAULT '',
    page_slug       TEXT NOT NULL DEFAULT '',
    issue_type      TEXT NOT NULL DEFAULT 'todo',
    severity        TEXT NOT NULL DEFAULT 'medium',
    title           TEXT NOT NULL,
    description     TEXT NOT NULL DEFAULT '',
    status          TEXT NOT NULL DEFAULT 'open',
    resolution_note TEXT NOT NULL DEFAULT '',
    created_by      TEXT NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_wiki_issues_kb ON wiki_issues (tenant_id, kb_id, status, updated_at DESC);

COMMENT ON TABLE wiki_issues IS 'Wiki 协同修订问题与自动巡检表';
COMMENT ON COLUMN wiki_issues.id IS '问题记录唯一标识';
COMMENT ON COLUMN wiki_issues.tenant_id IS '逻辑外键，关联租户 tenants.id';
COMMENT ON COLUMN wiki_issues.kb_id IS '逻辑外键，关联所属知识库 knowledge_bases.id';
COMMENT ON COLUMN wiki_issues.page_id IS '逻辑外键，关联页面 wiki_pages.id';
COMMENT ON COLUMN wiki_issues.page_slug IS '关联页面的 slug 标识';
COMMENT ON COLUMN wiki_issues.issue_type IS '问题分类：broken_link、outdated、contradiction、missing_source、todo';
COMMENT ON COLUMN wiki_issues.severity IS '严重级别：low、medium、high';
COMMENT ON COLUMN wiki_issues.title IS '问题标题';
COMMENT ON COLUMN wiki_issues.description IS '问题详细描述';
COMMENT ON COLUMN wiki_issues.status IS '处理状态：open 或 resolved';
COMMENT ON COLUMN wiki_issues.resolution_note IS '问题关闭或解决时的说明';
COMMENT ON COLUMN wiki_issues.created_by IS '逻辑外键，关联创建人 users.id';
COMMENT ON COLUMN wiki_issues.created_at IS '问题创建时间';
COMMENT ON COLUMN wiki_issues.updated_at IS '问题最后更新时间';
