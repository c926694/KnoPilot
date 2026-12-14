export interface User {
  id: string
  username: string
  tenant_id: string
  role: string
}

export interface AuthResult {
  token: string
  user: User
  tenant?: { id: string; name: string }
}

export interface KnowledgeConfig {
  name: string
  description: string
  visibility: 'tenant' | 'private'
  parent_chunk_size: number
  chunk_size: number
  chunk_overlap: number
  embedding_model: string
  vector_weight: number
  keyword_weight: number
  rerank_enabled: boolean
  rerank_top_k: number
  score_threshold: number
}

export interface KnowledgeBase extends KnowledgeConfig {
  id: string
  document_count?: number
  chunk_count?: number
  updated_at: string
}

export type DocumentStatus = 'pending' | 'parsing' | 'chunking' | 'embedding' | 'ready' | 'failed'

export interface KnowledgeDocument {
  id: string
  filename: string
  status: DocumentStatus
  file_ext: string
  file_size: number
  page_count: number
  error_message: string
  parent_chunk_count: number
  child_chunk_count: number
}

export interface RankedHit {
  chunk_id: string
  doc_id: string
  rank: number
  score: number
}

export interface KnowledgeSearchResult {
  contexts: (Citation & { content: string })[]
  citations: Citation[]
  trace: {
    vector_hits: RankedHit[]
    keyword_hits: RankedHit[]
    rrf_hits: RankedHit[]
    rerank_changes: { chunk_id: string; previous_rank: number; rank: number; score: number }[]
  }
}

export interface Chunk {
  id: string
  parent_chunk_id: string
  chunk_type: 'parent' | 'child'
  chunk_index: number
  content: string
  heading_path: string
  page_num: number
  start_offset: number
  end_offset: number
}

export interface Citation {
  index: number
  kb_id: string
  kb_name: string
  doc_id: string
  doc_name: string
  chunk_id: string
  page_num: number
  heading_path: string
  start_offset: number
  end_offset: number
  snippet: string
  score: number
}

export interface HitlRequest {
  approval_id: string
  tool_name: string
  args: unknown
  reason: string
}

export interface Usage {
  prompt_tokens: number
  completion_tokens: number
  total_tokens: number
}

export interface ChatStreamPayload {
  query: string
  kb_ids: string[]
  enable_web_search: boolean
  enable_sandbox?: boolean
  enable_collaboration?: boolean
  max_steps: number
}

interface AgentUpdate {
  run_id: string
  group_id: string
  task_name: string
  status: 'queued' | 'running' | 'succeeded' | 'failed' | 'interrupted'
}

export interface StreamPayloads {
  agent_spawned: AgentUpdate & { role: string; prompt: string }
  agent_status: AgentUpdate & { iterations?: number; error_message?: string }
  agent_message: { id?: string; group_id: string; from_member: string; to_member: string; content: string; created_at?: string }
  agent_completed: AgentUpdate & {
    result_summary: string; error_message?: string; iterations: number; duration_ms: number
    prompt_tokens?: number; completion_tokens?: number
  }
  thinking: { iteration: number; content: string }
  tool_call: { iteration: number; call_id: string; tool_name: string; args: unknown }
  tool_result: { iteration: number; call_id: string; tool_name: string; success: boolean; duration_ms: number; output: unknown; data?: unknown }
  citation: { citations: Citation[] }
  compaction: { round: number; tokens_before: number; tokens_after: number; messages_before: number; messages_after: number; summary: string }
  hitl_request: HitlRequest
  hitl_resolved: { approval_id: string; approved: boolean; note: string }
  answer_delta: { delta: string }
  done: { message_id: string; trace_id: string; citations: Citation[]; usage: Usage }
  error: { message: string }
}

export type StreamEvent = {
  [Type in keyof StreamPayloads]: { type: Type; data: StreamPayloads[Type] }
}[keyof StreamPayloads]

export type AgentStep = Extract<StreamEvent, { type: 'thinking' | 'tool_call' | 'tool_result' | 'compaction' | 'hitl_request' | 'hitl_resolved' }>

export interface ChatMessage {
  id: string
  role: 'user' | 'assistant' | 'system'
  content: string
  citations?: Citation[]
  agent_steps?: AgentStep[]
  trace_id?: string
}

export interface Session {
  id: string
  title: string
  kb_ids: string[] | null
  updated_at?: string
}

export interface SessionDetail {
  session: Session
  messages: ChatMessage[] | null
}

export type MemoryCategory = 'preference' | 'fact' | 'profile' | 'habit'

export interface MemoryInput {
  category: MemoryCategory
  topic: string
  content: string
}

export interface Memory extends MemoryInput {
  id: string
  source_session_id: string
}

export interface McpConfig {
  name: string
  allowed_kb_ids: string[]
  allowed_tools: string[]
  rate_limit_per_minute: number
  enabled: boolean
}

export interface McpEndpoint extends McpConfig {
  id: string
  api_key_prefix?: string
}

export type ServiceName = 'llm' | 'embedding' | 'rerank' | 'vlm' | 'web_search'

export type TenantSettings = Record<string, string>

export interface RuntimeStatus {
  chat_configured: boolean
  chat_source: string
  chat_model: string
  chat_base_url: string
  embedding_mode: string
  embedding_model: string
  rerank_configured: boolean
  rerank_source: string
  vlm_configured: boolean
  web_search_configured: boolean
}

export interface EvalCase {
  id?: string
  query: string
  expected_answer?: string
  expected_doc_ids?: string[]
  expected_chunk_ids?: string[]
}

export interface EvalDataset {
  id: string
  kb_id: string
  name: string
  description: string
  cases: EvalCase[]
}

export interface EvalDatasetInput {
  kb_id: string
  name: string
  description: string
  cases: EvalCase[]
}

export interface EvalMetrics {
  recall_at_k: number
  mrr: number
  ndcg: number
  avg_latency_ms: number
}

export interface EvalCaseResult {
  case_id?: string
  query: string
  vector_only?: unknown
  hybrid_rerank?: unknown
}

export interface EvalRun {
  id: string
  dataset_id: string
  top_k: number
  status: 'running' | 'completed' | 'failed'
  created_at: string
  vector_metrics: EvalMetrics
  hybrid_metrics: EvalMetrics
  case_results: EvalCaseResult[]
}

export interface EvalCaseDetail extends EvalCaseResult {
  expected_answer?: string
  expected_doc_ids?: string[]
  expected_chunk_ids?: string[]
}

export interface Trace extends Usage {
  id: string
  session_id: string
  query: string
  final_answer: string
  status: string
  error_message: string
  duration_ms: number
  created_at: string
}

export interface Span {
  id: string
  seq: number
  iteration: number
  span_type: string
  name: string
  input_data: unknown
  output_data: unknown
  status: string
  duration_ms: number
  prompt_tokens: number
  completion_tokens: number
  error_message: string
}

export interface TraceDetail {
  trace: Trace
  spans: Span[] | null
}

export interface McpEndpointCreated extends McpEndpoint {
  api_key: string
}

export interface SandboxFileEntry {
  path: string
  is_dir: boolean
  size: number
  mod_time: string
}

export interface SandboxExecResult {
  exit_code: number
  stdout: string
  stderr: string
  duration_ms: number
  status: 'ok' | 'blocked' | 'timeout' | 'error'
  error_message?: string
}

export interface SandboxExecution extends Omit<SandboxExecResult, 'stdout' | 'stderr'> {
  id: string
  tenant_id: string
  user_id: string
  session_id: string
  tool_name: string
  command: string
  work_dir: string
  target_path: string
  stdout_preview: string
  stderr_preview: string
  created_at: string
}

export interface CollabRun extends Omit<AgentUpdate, 'run_id'> {
  id: string
  tenant_id: string
  user_id: string
  parent_session_id: string
  parent_trace_id: string
  role: string
  prompt: string
  kb_ids: string[]
  result_summary: string
  error_message: string
  iterations: number
  prompt_tokens: number
  completion_tokens: number
  duration_ms: number
  created_at: string
  updated_at: string
}

export type CollabMessage = StreamPayloads['agent_message'] & {
  id: string
  tenant_id: string
  parent_session_id: string
  consumed: boolean
  created_at: string
}

export interface CollabSnapshot {
  runs: CollabRun[]
  messages: CollabMessage[]
}

export interface WikiPage {
  id: string
  tenant_id: string
  kb_id: string
  slug: string
  title: string
  page_type: string
  folder_path: string
  status: string
  summary: string
  content: string
  source_doc_ids: string[]
  outbound_links: string[]
  version: number
  created_by: string
  updated_by: string
  created_at: string
  updated_at: string
}

export interface WikiPageDetail {
  page: WikiPage
  backlinks: Pick<WikiPage, 'id' | 'slug' | 'title' | 'page_type'>[]
  source_docs: { id: string; filename: string; status?: string }[]
}

export interface WikiRevision {
  id: string
  tenant_id: string
  kb_id: string
  page_id: string
  version: number
  title: string
  content: string
  change_summary: string
  editor_id: string
  editor_name: string
  created_at: string
}

export interface WikiGraph {
  nodes: Pick<WikiPage, 'id' | 'slug' | 'title' | 'page_type' | 'folder_path' | 'status'>[]
  edges: { source_slug: string; target_slug: string; broken: boolean }[]
}

export interface WikiIssue {
  id: string
  tenant_id: string
  kb_id: string
  page_id: string
  page_slug: string
  issue_type: string
  severity: string
  title: string
  description: string
  status: string
  resolution_note: string
  created_by: string
  created_at: string
  updated_at: string
}

export interface WikiLintResult {
  scanned: number
  counts: Record<string, number>
  issues: WikiIssue[]
}

export interface BenchmarkSeedResult {
  kb: KnowledgeBase
  documents: KnowledgeDocument[]
  dataset: EvalDataset
}
