CREATE EXTENSION IF NOT EXISTS vector;

CREATE TABLE IF NOT EXISTS tenants (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    model_config JSONB NOT NULL DEFAULT '{}',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE tenants IS '租户工作空间与外部模型配置';
COMMENT ON COLUMN tenants.id IS '租户唯一标识，默认工作空间使用 default';
COMMENT ON COLUMN tenants.name IS '工作空间显示名称';
COMMENT ON COLUMN tenants.model_config IS '租户级外部模型和搜索服务的地址、密钥及模型名称';
COMMENT ON COLUMN tenants.created_at IS '工作空间创建时间';
COMMENT ON COLUMN tenants.updated_at IS '工作空间配置更新时间';

CREATE TABLE IF NOT EXISTS users (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL,
    username TEXT NOT NULL,
    password_hash TEXT NOT NULL,
    role TEXT NOT NULL DEFAULT 'member',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE users IS '租户成员账号与身份认证信息';
COMMENT ON COLUMN users.id IS '用户唯一标识';
COMMENT ON COLUMN users.tenant_id IS '所属租户标识，关联 tenants.id';
COMMENT ON COLUMN users.username IS '同一租户内唯一的登录账号';
COMMENT ON COLUMN users.password_hash IS '用于认证的 bcrypt 密码哈希';
COMMENT ON COLUMN users.role IS '租户内角色，admin 为管理员，member 为普通成员';
COMMENT ON COLUMN users.created_at IS '账号注册时间';
COMMENT ON COLUMN users.updated_at IS '账号信息更新时间';

CREATE TABLE IF NOT EXISTS knowledge_bases (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL,
    owner_user_id TEXT NOT NULL,
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    visibility TEXT NOT NULL DEFAULT 'tenant',
    parent_chunk_size INT NOT NULL DEFAULT 1200,
    chunk_size INT NOT NULL DEFAULT 400,
    chunk_overlap INT NOT NULL DEFAULT 80,
    embedding_model TEXT NOT NULL DEFAULT 'local-hash-384',
    vector_weight DOUBLE PRECISION NOT NULL DEFAULT 0.65,
    keyword_weight DOUBLE PRECISION NOT NULL DEFAULT 0.35,
    rerank_enabled BOOLEAN NOT NULL DEFAULT TRUE,
    rerank_top_k INT NOT NULL DEFAULT 6,
    score_threshold DOUBLE PRECISION NOT NULL DEFAULT 0.05,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE knowledge_bases IS '知识库的所有权、可见范围及检索配置';
COMMENT ON COLUMN knowledge_bases.id IS '知识库唯一标识';
COMMENT ON COLUMN knowledge_bases.tenant_id IS '所属租户标识，关联 tenants.id';
COMMENT ON COLUMN knowledge_bases.owner_user_id IS '创建者标识，关联 users.id';
COMMENT ON COLUMN knowledge_bases.name IS '知识库显示名称';
COMMENT ON COLUMN knowledge_bases.description IS '知识库用途说明';
COMMENT ON COLUMN knowledge_bases.visibility IS 'tenant 表示租户可见，private 表示仅创建者可见';
COMMENT ON COLUMN knowledge_bases.parent_chunk_size IS '父分片的最大字符数';
COMMENT ON COLUMN knowledge_bases.chunk_size IS '子分片的最大字符数';
COMMENT ON COLUMN knowledge_bases.chunk_overlap IS '相邻子分片的重叠字符数';
COMMENT ON COLUMN knowledge_bases.embedding_model IS '生成分片向量使用的模型名称';
COMMENT ON COLUMN knowledge_bases.vector_weight IS '混合检索中向量召回的权重';
COMMENT ON COLUMN knowledge_bases.keyword_weight IS '混合检索中关键词召回的权重';
COMMENT ON COLUMN knowledge_bases.rerank_enabled IS '是否启用相关性重排';
COMMENT ON COLUMN knowledge_bases.rerank_top_k IS '重排后返回的结果数量上限';
COMMENT ON COLUMN knowledge_bases.score_threshold IS '重排结果的最低相关性分数';
COMMENT ON COLUMN knowledge_bases.created_at IS '知识库创建时间';
COMMENT ON COLUMN knowledge_bases.updated_at IS '知识库配置更新时间';

CREATE TABLE IF NOT EXISTS documents (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL,
    kb_id TEXT NOT NULL,
    uploader_user_id TEXT NOT NULL,
    filename TEXT NOT NULL,
    file_ext TEXT NOT NULL,
    mime_type TEXT NOT NULL DEFAULT '',
    file_size BIGINT NOT NULL DEFAULT 0,
    file_hash TEXT NOT NULL,
    storage_key TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending',
    error_message TEXT NOT NULL DEFAULT '',
    page_count INT NOT NULL DEFAULT 1,
    parent_chunk_count INT NOT NULL DEFAULT 0,
    child_chunk_count INT NOT NULL DEFAULT 0,
    summary TEXT NOT NULL DEFAULT '',
    version INT NOT NULL DEFAULT 1,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE documents IS '上传文档的文件信息、对象地址与异步入库进度';
COMMENT ON COLUMN documents.id IS '文档唯一标识';
COMMENT ON COLUMN documents.tenant_id IS '所属租户标识，关联 tenants.id';
COMMENT ON COLUMN documents.kb_id IS '所属知识库标识，关联 knowledge_bases.id';
COMMENT ON COLUMN documents.uploader_user_id IS '上传者标识，关联 users.id';
COMMENT ON COLUMN documents.filename IS '上传时的原始文件名';
COMMENT ON COLUMN documents.file_ext IS '用于选择解析器的文件扩展名';
COMMENT ON COLUMN documents.mime_type IS '文件的 MIME 类型';
COMMENT ON COLUMN documents.file_size IS '文件字节数';
COMMENT ON COLUMN documents.file_hash IS '文件内容的 SHA256 哈希，用于去重和识别重传';
COMMENT ON COLUMN documents.storage_key IS '原始文件在 MinIO 中的对象键';
COMMENT ON COLUMN documents.status IS '异步入库状态，取值为 pending、parsing、chunking、embedding、ready 或 failed';
COMMENT ON COLUMN documents.error_message IS '文档入库失败时的错误说明';
COMMENT ON COLUMN documents.page_count IS '解析后的文档总页数';
COMMENT ON COLUMN documents.parent_chunk_count IS '已生成的父分片数量';
COMMENT ON COLUMN documents.child_chunk_count IS '已生成的子分片数量';
COMMENT ON COLUMN documents.summary IS '文档目录工具可展示的内容摘要';
COMMENT ON COLUMN documents.version IS '文档重传时递增的版本号';
COMMENT ON COLUMN documents.created_at IS '文档首次上传时间';
COMMENT ON COLUMN documents.updated_at IS '文档状态或文件信息更新时间';

CREATE TABLE IF NOT EXISTS document_chunks (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL,
    kb_id TEXT NOT NULL,
    doc_id TEXT NOT NULL,
    parent_chunk_id TEXT NOT NULL DEFAULT '',
    chunk_type TEXT NOT NULL,
    chunk_index INT NOT NULL,
    content TEXT NOT NULL,
    heading_path TEXT NOT NULL DEFAULT '',
    page_num INT NOT NULL DEFAULT 1,
    start_offset INT NOT NULL DEFAULT 0,
    end_offset INT NOT NULL DEFAULT 0,
    visibility TEXT NOT NULL DEFAULT 'tenant',
    owner_user_id TEXT NOT NULL DEFAULT '',
    metadata JSONB NOT NULL DEFAULT '{}',
    tsv TSVECTOR,
    embedding vector(384),
    token_count INT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE document_chunks IS '文档父子分片、检索索引与可见范围';
COMMENT ON COLUMN document_chunks.id IS '分片唯一标识';
COMMENT ON COLUMN document_chunks.tenant_id IS '所属租户标识，用于限制检索范围';
COMMENT ON COLUMN document_chunks.kb_id IS '所属知识库标识，用于限制检索范围';
COMMENT ON COLUMN document_chunks.doc_id IS '原始文档标识，关联 documents.id';
COMMENT ON COLUMN document_chunks.parent_chunk_id IS '子分片关联的父分片标识，父分片使用空字符串';
COMMENT ON COLUMN document_chunks.chunk_type IS '分片层级，parent 为父分片，child 为子分片';
COMMENT ON COLUMN document_chunks.chunk_index IS '分片在原始文档中的顺序编号';
COMMENT ON COLUMN document_chunks.content IS '用于检索和引用的分片正文';
COMMENT ON COLUMN document_chunks.heading_path IS '原始文档中的章节标题层级';
COMMENT ON COLUMN document_chunks.page_num IS '分片所在页码，从 1 开始';
COMMENT ON COLUMN document_chunks.start_offset IS '正文在原始文档中的起始字符位置，按 rune 计数';
COMMENT ON COLUMN document_chunks.end_offset IS '正文在原始文档中的结束字符位置，按 rune 计数';
COMMENT ON COLUMN document_chunks.visibility IS '从知识库同步的检索可见范围';
COMMENT ON COLUMN document_chunks.owner_user_id IS '知识库创建者标识，用于校验私有分片的读取权限';
COMMENT ON COLUMN document_chunks.metadata IS '保存租户、知识库、可见范围、所有者和文档名称等检索元数据';
COMMENT ON COLUMN document_chunks.tsv IS '用于关键词召回的全文索引词项';
COMMENT ON COLUMN document_chunks.embedding IS '子分片的 384 维语义向量，用于计算余弦距离';
COMMENT ON COLUMN document_chunks.token_count IS '估算的正文 Token 数';
COMMENT ON COLUMN document_chunks.created_at IS '分片生成时间';
COMMENT ON COLUMN document_chunks.updated_at IS '分片内容或元数据更新时间';

CREATE TABLE IF NOT EXISTS chat_sessions (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL,
    user_id TEXT NOT NULL,
    title TEXT NOT NULL DEFAULT '新对话',
    kb_ids JSONB NOT NULL DEFAULT '[]',
    compaction_summary TEXT NOT NULL DEFAULT '',
    compacted_until_msg_id TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE chat_sessions IS '多轮对话会话、知识库选择与上下文摘要';
COMMENT ON COLUMN chat_sessions.id IS '会话唯一标识';
COMMENT ON COLUMN chat_sessions.tenant_id IS '所属租户标识，关联 tenants.id';
COMMENT ON COLUMN chat_sessions.user_id IS '会话所属用户标识，关联 users.id';
COMMENT ON COLUMN chat_sessions.title IS '前端展示的会话标题';
COMMENT ON COLUMN chat_sessions.kb_ids IS '当前会话授权检索的知识库标识数组';
COMMENT ON COLUMN chat_sessions.compaction_summary IS '最近一次上下文压缩的结构化摘要';
COMMENT ON COLUMN chat_sessions.compacted_until_msg_id IS '摘要覆盖的最后一条消息标识，关联 chat_messages.id';
COMMENT ON COLUMN chat_sessions.created_at IS '会话创建时间';
COMMENT ON COLUMN chat_sessions.updated_at IS '会话最近活跃时间';

CREATE TABLE IF NOT EXISTS chat_messages (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    role TEXT NOT NULL,
    content TEXT NOT NULL,
    citations JSONB NOT NULL DEFAULT '[]',
    agent_steps JSONB NOT NULL DEFAULT '[]',
    trace_id TEXT NOT NULL DEFAULT '',
    prompt_tokens INT NOT NULL DEFAULT 0,
    completion_tokens INT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE chat_messages IS '会话消息、引用来源和 Agent 执行步骤';
COMMENT ON COLUMN chat_messages.id IS '消息唯一标识';
COMMENT ON COLUMN chat_messages.tenant_id IS '所属租户标识，关联 tenants.id';
COMMENT ON COLUMN chat_messages.session_id IS '所属会话标识，关联 chat_sessions.id';
COMMENT ON COLUMN chat_messages.role IS '消息发送角色，取值为 user、assistant 或 system';
COMMENT ON COLUMN chat_messages.content IS '消息正文内容';
COMMENT ON COLUMN chat_messages.citations IS '回答引用的原文来源，包含编号、文档、页码和摘录';
COMMENT ON COLUMN chat_messages.agent_steps IS '思考、工具调用、工具返回、压缩等执行步骤摘要';
COMMENT ON COLUMN chat_messages.trace_id IS '关联的全链路追踪标识，关联 agent_traces.id';
COMMENT ON COLUMN chat_messages.prompt_tokens IS '本轮模型输入 Token 数';
COMMENT ON COLUMN chat_messages.completion_tokens IS '本轮模型输出 Token 数';
COMMENT ON COLUMN chat_messages.created_at IS '消息创建时间';

CREATE TABLE IF NOT EXISTS agent_approvals (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL,
    user_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    trace_id TEXT NOT NULL DEFAULT '',
    tool_name TEXT NOT NULL,
    tool_args JSONB NOT NULL DEFAULT '{}',
    reason TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'pending',
    decision_note TEXT NOT NULL DEFAULT '',
    resolved_by TEXT NOT NULL DEFAULT '',
    resolved_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE agent_approvals IS '需要用户确认的工具调用及审批结果';
COMMENT ON COLUMN agent_approvals.id IS '人工审批单唯一标识';
COMMENT ON COLUMN agent_approvals.tenant_id IS '所属租户标识，关联 tenants.id';
COMMENT ON COLUMN agent_approvals.user_id IS '发起会话的用户标识，关联 users.id';
COMMENT ON COLUMN agent_approvals.session_id IS '关联的会话标识，关联 chat_sessions.id';
COMMENT ON COLUMN agent_approvals.trace_id IS '关联的追踪标识，关联 agent_traces.id';
COMMENT ON COLUMN agent_approvals.tool_name IS '待审批的工具名称';
COMMENT ON COLUMN agent_approvals.tool_args IS '审批通过后用于执行的工具参数';
COMMENT ON COLUMN agent_approvals.reason IS '请求用户确认的原因';
COMMENT ON COLUMN agent_approvals.status IS '审批状态，取值为 pending、approved、rejected 或 expired';
COMMENT ON COLUMN agent_approvals.decision_note IS '用户提交的审批说明';
COMMENT ON COLUMN agent_approvals.resolved_by IS '审批处理者标识，关联 users.id';
COMMENT ON COLUMN agent_approvals.resolved_at IS '审批完成时间';
COMMENT ON COLUMN agent_approvals.created_at IS '审批请求发起时间';

CREATE TABLE IF NOT EXISTS user_memories (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL,
    user_id TEXT NOT NULL,
    category TEXT NOT NULL DEFAULT 'fact',
    topic TEXT NOT NULL DEFAULT '',
    content TEXT NOT NULL,
    source_session_id TEXT NOT NULL DEFAULT '',
    confirmed BOOLEAN NOT NULL DEFAULT TRUE,
    embedding vector(384),
    tsv TSVECTOR,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE user_memories IS '用户跨会话保存的长期记忆及检索索引';
COMMENT ON COLUMN user_memories.id IS '记忆条目唯一标识';
COMMENT ON COLUMN user_memories.tenant_id IS '所属租户标识，关联 tenants.id';
COMMENT ON COLUMN user_memories.user_id IS '记忆所属用户标识，关联 users.id';
COMMENT ON COLUMN user_memories.category IS '记忆类型，取值为 preference、fact、profile 或 habit';
COMMENT ON COLUMN user_memories.topic IS '记忆条目的主题标题';
COMMENT ON COLUMN user_memories.content IS '可供后续会话参考的记忆正文';
COMMENT ON COLUMN user_memories.source_session_id IS '提炼记忆的来源会话标识，关联 chat_sessions.id';
COMMENT ON COLUMN user_memories.confirmed IS '记忆是否已确认生效';
COMMENT ON COLUMN user_memories.embedding IS '用于语义召回的 384 维记忆向量';
COMMENT ON COLUMN user_memories.tsv IS '用于关键词召回的记忆全文词项';
COMMENT ON COLUMN user_memories.created_at IS '记忆条目创建时间';
COMMENT ON COLUMN user_memories.updated_at IS '记忆条目更新时间';

CREATE TABLE IF NOT EXISTS mcp_endpoints (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL,
    owner_user_id TEXT NOT NULL,
    name TEXT NOT NULL,
    api_key_hash TEXT NOT NULL,
    api_key_prefix TEXT NOT NULL,
    allowed_kb_ids JSONB NOT NULL DEFAULT '[]',
    allowed_tools JSONB NOT NULL DEFAULT '["search_knowledge","list_documents","read_document"]',
    rate_limit_per_minute INT NOT NULL DEFAULT 60,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    last_used_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE mcp_endpoints IS 'MCP 协议端点、授权范围与限流设置';
COMMENT ON COLUMN mcp_endpoints.id IS '用于 MCP 访问路径的端点唯一标识';
COMMENT ON COLUMN mcp_endpoints.tenant_id IS '所属租户标识，关联 tenants.id';
COMMENT ON COLUMN mcp_endpoints.owner_user_id IS '端点创建者标识，关联 users.id';
COMMENT ON COLUMN mcp_endpoints.name IS '端点显示名称';
COMMENT ON COLUMN mcp_endpoints.api_key_hash IS '用于认证的 API Key SHA256 哈希';
COMMENT ON COLUMN mcp_endpoints.api_key_prefix IS '用于界面识别的 API Key 脱敏前缀';
COMMENT ON COLUMN mcp_endpoints.allowed_kb_ids IS '授权访问的知识库标识列表';
COMMENT ON COLUMN mcp_endpoints.allowed_tools IS '端点可以调用的工具名称列表';
COMMENT ON COLUMN mcp_endpoints.rate_limit_per_minute IS '每分钟允许访问的请求数';
COMMENT ON COLUMN mcp_endpoints.enabled IS '是否允许访问该端点';
COMMENT ON COLUMN mcp_endpoints.last_used_at IS '端点最近一次访问时间';
COMMENT ON COLUMN mcp_endpoints.created_at IS '端点创建时间';
COMMENT ON COLUMN mcp_endpoints.updated_at IS '端点配置更新时间';

CREATE TABLE IF NOT EXISTS eval_datasets (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL,
    kb_id TEXT NOT NULL,
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    cases JSONB NOT NULL DEFAULT '[]',
    created_by TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE eval_datasets IS '知识库检索的离线评测集与用例';
COMMENT ON COLUMN eval_datasets.id IS '评测集唯一标识';
COMMENT ON COLUMN eval_datasets.tenant_id IS '所属租户标识，关联 tenants.id';
COMMENT ON COLUMN eval_datasets.kb_id IS '评测目标知识库标识，关联 knowledge_bases.id';
COMMENT ON COLUMN eval_datasets.name IS '评测集显示名称';
COMMENT ON COLUMN eval_datasets.description IS '评测集用途说明';
COMMENT ON COLUMN eval_datasets.cases IS '评测问题及其预期回答、文档标识和分片标识列表';
COMMENT ON COLUMN eval_datasets.created_by IS '创建者标识，关联 users.id';
COMMENT ON COLUMN eval_datasets.created_at IS '评测集创建时间';
COMMENT ON COLUMN eval_datasets.updated_at IS '评测集更新时间';

CREATE TABLE IF NOT EXISTS eval_runs (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL,
    dataset_id TEXT NOT NULL,
    kb_id TEXT NOT NULL,
    top_k INT NOT NULL DEFAULT 5,
    status TEXT NOT NULL DEFAULT 'running',
    vector_metrics JSONB NOT NULL DEFAULT '{}',
    hybrid_metrics JSONB NOT NULL DEFAULT '{}',
    case_results JSONB NOT NULL DEFAULT '[]',
    created_by TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    completed_at TIMESTAMPTZ
);

COMMENT ON TABLE eval_runs IS '检索评测运行记录、指标及用例结果';
COMMENT ON COLUMN eval_runs.id IS '评测运行唯一标识';
COMMENT ON COLUMN eval_runs.tenant_id IS '所属租户标识，关联 tenants.id';
COMMENT ON COLUMN eval_runs.dataset_id IS '运行使用的评测集标识，关联 eval_datasets.id';
COMMENT ON COLUMN eval_runs.kb_id IS '评测目标知识库标识，关联 knowledge_bases.id';
COMMENT ON COLUMN eval_runs.top_k IS '计算召回指标时保留的结果数量';
COMMENT ON COLUMN eval_runs.status IS '运行状态，取值为 running、completed 或 failed';
COMMENT ON COLUMN eval_runs.vector_metrics IS '纯向量策略的召回、排名和耗时汇总';
COMMENT ON COLUMN eval_runs.hybrid_metrics IS '混合检索和重排策略的召回、排名和耗时汇总';
COMMENT ON COLUMN eval_runs.case_results IS '每个评测用例在两种策略下的命中明细与指标';
COMMENT ON COLUMN eval_runs.created_by IS '评测发起者标识，关联 users.id';
COMMENT ON COLUMN eval_runs.created_at IS '评测开始时间';
COMMENT ON COLUMN eval_runs.completed_at IS '评测结束时间';

CREATE TABLE IF NOT EXISTS agent_traces (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL,
    user_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    message_id TEXT NOT NULL DEFAULT '',
    query TEXT NOT NULL,
    final_answer TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'running',
    error_message TEXT NOT NULL DEFAULT '',
    step_count INT NOT NULL DEFAULT 0,
    prompt_tokens INT NOT NULL DEFAULT 0,
    completion_tokens INT NOT NULL DEFAULT 0,
    total_tokens INT NOT NULL DEFAULT 0,
    duration_ms BIGINT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE agent_traces IS 'Agent 单轮对话的全链路追踪主记录';
COMMENT ON COLUMN agent_traces.id IS '追踪记录唯一标识';
COMMENT ON COLUMN agent_traces.tenant_id IS '所属租户标识，关联 tenants.id';
COMMENT ON COLUMN agent_traces.user_id IS '发起对话的用户标识，关联 users.id';
COMMENT ON COLUMN agent_traces.session_id IS '所属对话会话标识，关联 chat_sessions.id';
COMMENT ON COLUMN agent_traces.message_id IS '本轮对应的助手消息标识，关联 chat_messages.id';
COMMENT ON COLUMN agent_traces.query IS '用户在本轮输入的原始问题';
COMMENT ON COLUMN agent_traces.final_answer IS 'Agent 生成的最终回答';
COMMENT ON COLUMN agent_traces.status IS '运行状态，取值为 running、completed、failed 或 cancelled';
COMMENT ON COLUMN agent_traces.error_message IS '追踪记录中的执行失败说明';
COMMENT ON COLUMN agent_traces.step_count IS '本轮 ReAct 迭代总次数';
COMMENT ON COLUMN agent_traces.prompt_tokens IS '本轮所有模型调用的输入 Token 数';
COMMENT ON COLUMN agent_traces.completion_tokens IS '本轮所有模型调用的输出 Token 数';
COMMENT ON COLUMN agent_traces.total_tokens IS '本轮累计消耗的 Token 总数';
COMMENT ON COLUMN agent_traces.duration_ms IS '从接收提问到完成执行的总毫秒数';
COMMENT ON COLUMN agent_traces.created_at IS '本轮 Agent 执行开始时间';

CREATE TABLE IF NOT EXISTS agent_trace_spans (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL,
    trace_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    seq INT NOT NULL,
    iteration INT NOT NULL DEFAULT 0,
    span_type TEXT NOT NULL,
    name TEXT NOT NULL,
    input_data JSONB NOT NULL DEFAULT '{}',
    output_data JSONB NOT NULL DEFAULT '{}',
    prompt_tokens INT NOT NULL DEFAULT 0,
    completion_tokens INT NOT NULL DEFAULT 0,
    duration_ms BIGINT NOT NULL DEFAULT 0,
    status TEXT NOT NULL DEFAULT 'ok',
    error_message TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE agent_trace_spans IS 'Agent 追踪各执行步骤的明细与回放数据';
COMMENT ON COLUMN agent_trace_spans.id IS '执行步骤唯一标识';
COMMENT ON COLUMN agent_trace_spans.tenant_id IS '所属租户标识，关联 tenants.id';
COMMENT ON COLUMN agent_trace_spans.trace_id IS '所属追踪记录标识，关联 agent_traces.id';
COMMENT ON COLUMN agent_trace_spans.session_id IS '所属会话标识，用于按会话回放步骤';
COMMENT ON COLUMN agent_trace_spans.seq IS '步骤在本轮追踪中的顺序编号';
COMMENT ON COLUMN agent_trace_spans.iteration IS '步骤所属的 ReAct 轮次';
COMMENT ON COLUMN agent_trace_spans.span_type IS '步骤类型，取值为 llm_think、tool_call、retrieval、compaction、hitl 或 finalize';
COMMENT ON COLUMN agent_trace_spans.name IS '步骤显示名称或调用的工具名称';
COMMENT ON COLUMN agent_trace_spans.input_data IS '步骤输入数据，包含工具参数或检索问题';
COMMENT ON COLUMN agent_trace_spans.output_data IS '步骤返回数据，可包含检索分数与重排名次';
COMMENT ON COLUMN agent_trace_spans.prompt_tokens IS '该步骤消耗的输入 Token 数';
COMMENT ON COLUMN agent_trace_spans.completion_tokens IS '该步骤消耗的输出 Token 数';
COMMENT ON COLUMN agent_trace_spans.duration_ms IS '步骤用时毫秒数';
COMMENT ON COLUMN agent_trace_spans.status IS '步骤状态，取值为 ok、error 或 blocked';
COMMENT ON COLUMN agent_trace_spans.error_message IS '步骤执行失败时的说明';
COMMENT ON COLUMN agent_trace_spans.created_at IS '步骤记录创建时间';

CREATE UNIQUE INDEX IF NOT EXISTS idx_users_tenant_username ON users (tenant_id, username);
CREATE UNIQUE INDEX IF NOT EXISTS idx_documents_tenant_kb_hash ON documents (tenant_id, kb_id, file_hash);
CREATE INDEX IF NOT EXISTS idx_knowledge_bases_tenant_created ON knowledge_bases (tenant_id, created_at DESC, id);
CREATE INDEX IF NOT EXISTS idx_chunks_scope ON document_chunks (tenant_id, kb_id, chunk_type);
CREATE INDEX IF NOT EXISTS idx_chunks_doc ON document_chunks (doc_id, chunk_type, chunk_index);
CREATE INDEX IF NOT EXISTS idx_chunks_tsv ON document_chunks USING GIN (tsv);
CREATE INDEX IF NOT EXISTS idx_chunks_embedding ON document_chunks USING HNSW (embedding vector_cosine_ops);
CREATE INDEX IF NOT EXISTS idx_memories_scope ON user_memories (tenant_id, user_id);
CREATE INDEX IF NOT EXISTS idx_memories_tsv ON user_memories USING GIN (tsv);
CREATE INDEX IF NOT EXISTS idx_memories_embedding ON user_memories USING HNSW (embedding vector_cosine_ops);
CREATE INDEX IF NOT EXISTS idx_sessions_owner ON chat_sessions (tenant_id, user_id, updated_at DESC, id);
CREATE INDEX IF NOT EXISTS idx_messages_session ON chat_messages (tenant_id, session_id, created_at, id);
CREATE INDEX IF NOT EXISTS idx_approvals_owner ON agent_approvals (tenant_id, user_id, created_at DESC, id);
CREATE INDEX IF NOT EXISTS idx_traces_owner ON agent_traces (tenant_id, user_id, created_at DESC, id);
CREATE INDEX IF NOT EXISTS idx_traces_session ON agent_traces (tenant_id, user_id, session_id, created_at DESC, id);
CREATE INDEX IF NOT EXISTS idx_trace_spans_trace ON agent_trace_spans (tenant_id, trace_id, seq);
