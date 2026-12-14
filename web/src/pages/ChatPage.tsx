import { useEffect, useId, useRef, useState } from 'react'
import type { PhrasingContent, Root } from 'mdast'
import { useLocation, useNavigate, useParams } from 'react-router'
import ReactMarkdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import { SKIP, visit } from 'unist-util-visit'
import {
  ArrowRight, ArrowUp, BookOpen, Check, ChevronDown, ClipboardList, FileSearch, Globe2,
  LibraryBig, Network, Terminal, Orbit, ScanSearch, Sparkles, Square, X,
} from 'lucide-react'
import { api, errorMessage, streamChat } from '../api/client'
import { useAction, useApi } from '../api/hooks'
import type { AgentStep, ChatMessage, Citation, HitlRequest, KnowledgeBase, Session, SessionDetail } from '../api/types'
import { Button, ChoiceList, Disclosure, Field, Icon, Json, Notice, Sheet } from '../components/ui'
import { CollabPanel, combineAgents, type CollabEvent } from '../components/CollabPanel'
import { SandboxDrawer } from '../components/SandboxDrawer'
import type { CollabSnapshot } from '../api/types'
import { useWorkspaceResources } from '../context/WorkspaceResources'

const suggestions = [
  { icon: ScanSearch, question: '知识库里有哪些文档？', detail: '查看可以检索的知识库与文档' },
  { icon: ClipboardList, question: '请总结知识库里的关键内容', detail: '提取要点并标注引用来源' },
  { icon: FileSearch, question: '请找出文档里的操作步骤', detail: '把文档内容整理成操作指南' },
  { icon: BookOpen, question: '请按主题整理现有知识库', detail: '梳理资料主题和相关文档' },
]

function stepTitle(step: AgentStep) {
  if (step.type === 'thinking') return `推理 · 第 ${step.data.iteration} 轮`
  if (step.type === 'tool_call') return `工具调用 · ${step.data.tool_name}`
  if (step.type === 'tool_result') return `工具结果 · ${step.data.tool_name}`
  if (step.type === 'compaction') return `上下文压缩 · 第 ${step.data.round} 轮`
  if (step.type === 'hitl_request') return `等待人工确认 · ${step.data.tool_name}`
  return '人工确认已处理'
}

function StepContent({ step }: { step: AgentStep }) {
  if (step.type === 'thinking') return <p className="step-thinking">{step.data.content}</p>
  if (step.type === 'tool_call') return <Disclosure title="查看工具参数"><Json data={step.data.args} /></Disclosure>
  if (step.type === 'tool_result') return <Disclosure title="查看工具输出">
    <Json data={step.data.output ?? step.data.data} />
  </Disclosure>
  if (step.type === 'compaction') return <div className="step-detail">
    <p>{step.data.summary}</p>
    <small>Token {step.data.tokens_before} → {step.data.tokens_after} · 消息 {step.data.messages_before} → {step.data.messages_after}</small>
  </div>
  if (step.type === 'hitl_request') return <p className="step-thinking">{step.data.reason}</p>
  return <p className="step-thinking">{step.data.approved ? '已批准' : '已拒绝'}{step.data.note && ` · ${step.data.note}`}</p>
}

const stepTypes = new Set(['thinking', 'tool_call', 'tool_result', 'compaction', 'hitl_request', 'hitl_resolved'])

function AgentSteps({ steps }: { steps: AgentStep[] }) {
  const validSteps = steps.filter(step => stepTypes.has(step.type))
  if (!validSteps.length) return null
  return <details className="agent-steps">
    <summary><Icon icon={Sparkles} size={16} /><span>Agent 推理过程</span><small>{validSteps.length} 步</small><Icon icon={ChevronDown} size={16} className="agent-chevron" /></summary>
    <div className="agent-step-list">{validSteps.map((step, index) => <article className="agent-step" key={`${step.type}-${index}`}>
      <div className="agent-step-heading"><span className="step-dot" /><strong>{stepTitle(step)}</strong>
        {step.type === 'tool_result' && <>
          <span className={`result-pill ${step.data.success ? 'is-success' : 'is-failure'}`}>
            <Icon icon={step.data.success ? Check : X} size={13} />{step.data.success ? '成功' : '失败'}
          </span><small>{step.data.duration_ms} ms</small>
        </>}
      </div>
      <StepContent step={step} />
    </article>)}</div>
  </details>
}

function remarkCitations() {
  return (tree: Root) => {
    visit(tree, (node, index, parent) => {
      if (node.type === 'link' || node.type === 'linkReference') return SKIP
      if (node.type !== 'text' || index === undefined || !parent) return
      const parts: PhrasingContent[] = []
      let end = 0
      for (const match of node.value.matchAll(/\[(\d+)\]/g)) {
        if (match.index > end) parts.push({ type: 'text', value: node.value.slice(end, match.index) })
        parts.push({ type: 'link', url: `#citation-${match[1]}`, children: [{ type: 'text', value: match[0] }] })
        end = match.index + match[0].length
      }
      if (!parts.length) return
      if (end < node.value.length) parts.push({ type: 'text', value: node.value.slice(end) })
      parent.children.splice(index, 1, ...parts)
      return index + parts.length
    })
  }
}

function MessageBody({ content, citations, onCitation }: {
  content: string; citations: Citation[]; onCitation: (citation: Citation) => void
}) {
  return <ReactMarkdown remarkPlugins={[remarkGfm, remarkCitations]} components={{
    a: ({ href, children }) => {
      if (href?.startsWith('#citation-')) {
        const index = Number(href.slice('#citation-'.length))
        const citation = citations.find(item => item.index === index)
        return citation ? <button type="button" className="citation-chip" aria-label={`查看引用 ${index}`} onClick={() => onCitation(citation)}>{children}</button> : <span>{children}</span>
      }
      return <a href={href} target="_blank" rel="noreferrer">{children}</a>
    },
  }}>{content}</ReactMarkdown>
}

function CitationDetails({ citation, onClose }: { citation: Citation; onClose: () => void }) {
  return <Sheet title="引用来源" drawer onClose={onClose}>
    <div className="citation-source">
      <span className="kind-pill">引用 {citation.index}</span>
      <h3>{citation.doc_name}</h3>
      <dl className="citation-meta">
        <div><dt>知识库</dt><dd>{citation.kb_name}</dd></div>
        {citation.heading_path && <div><dt>章节</dt><dd>{citation.heading_path}</dd></div>}
        {citation.page_num > 0 && <div><dt>页码</dt><dd>{citation.page_num}</dd></div>}
        <div><dt>相关度</dt><dd>{(citation.score * 100).toFixed(1)}%</dd></div>
      </dl>
    </div>
    {/* 后端提供的字符位置针对整份文档，原文片段已按来源范围截取。 */}
    <section className="citation-excerpt" aria-label="原文片段"><mark>{citation.snippet}</mark></section>
  </Sheet>
}

interface ToolOptions { sandbox: boolean; collaboration: boolean }

function Composer({ query, setQuery, knowledge, selectedIds, setScope, webSearch, setWebSearch, tools, setTools, streaming, disabled, onSend, onStop }: {
  query: string; setQuery: (value: string) => void; knowledge: KnowledgeBase[]; selectedIds: string[]; setScope: (ids: string[]) => void
  tools: ToolOptions; setTools: (tools: ToolOptions) => void
  webSearch: boolean; setWebSearch: (enabled: boolean) => void; streaming: boolean; disabled: boolean; onSend: () => void; onStop: () => void
}) {
  const queryId = useId()
  const scopeMenu = useRef<HTMLDetailsElement>(null)
  const knowledgeLabel = selectedIds.length === 1
    ? knowledge.find(item => item.id === selectedIds[0])?.name ?? '已选择 1 个知识库'
    : selectedIds.length ? `已选择 ${selectedIds.length} 个知识库` : '全部可见知识库'

  useEffect(() => {
    function closeScope(event: PointerEvent) {
      if (scopeMenu.current?.open && event.target instanceof Node && !scopeMenu.current.contains(event.target)) {
        scopeMenu.current.open = false
      }
    }
    document.addEventListener('pointerdown', closeScope)
    return () => document.removeEventListener('pointerdown', closeScope)
  }, [])

  return <form className="composer" onSubmit={event => { event.preventDefault(); onSend() }}>
    <label className="visually-hidden" htmlFor={queryId}>输入问题</label>
    <textarea id={queryId} rows={2} value={query} onChange={event => setQuery(event.target.value)} placeholder="向 KnoPilot 提问…"
      onKeyDown={event => {
        if (event.key === 'Enter' && !event.shiftKey && !event.nativeEvent.isComposing) {
          event.preventDefault()
          event.currentTarget.form?.requestSubmit()
        }
      }} />
    <div className="composer-footer">
      <div className="composer-tools">
        <details className="scope-picker" ref={scopeMenu} onKeyDown={event => {
          if (event.key === 'Escape' && event.currentTarget.open) {
            event.stopPropagation()
            event.currentTarget.open = false
            event.currentTarget.querySelector('summary')?.focus()
          }
        }}>
          <summary className={`composer-pill ${selectedIds.length ? 'pill-active' : ''}`} title="选择知识库">
            <Icon icon={LibraryBig} size={16} /><span>{knowledgeLabel}</span><Icon icon={ChevronDown} size={13} />
          </summary>
          <div className="scope-menu">
            <ChoiceList label="选择知识库" options={knowledge} value={selectedIds} onChange={setScope} disabled={disabled || streaming} />
            <small>清空选择后，检索全部可见知识库。</small>
          </div>
        </details>
        <button type="button" className={`composer-pill ${webSearch ? 'pill-active' : ''}`} aria-pressed={webSearch} onClick={() => setWebSearch(!webSearch)}>
          <Icon icon={Globe2} size={16} /><span>联网搜索</span>
        </button>
        {([['sandbox', Terminal, 'Shell 沙箱'], ['collaboration', Network, '多 Agent 协作']] as const).map(([key, icon, label]) =>
          <button key={key} type="button" className={'composer-pill' + (tools[key] ? ' pill-active' : '')} aria-pressed={tools[key]}
            onClick={() => setTools({ ...tools, [key]: !tools[key] })}><Icon icon={icon} size={16} /><span>{label}</span></button>)}
      </div>
      {streaming ? <button type="button" className="send-button stop-button" aria-label="停止生成" title="停止生成" onClick={onStop}><Icon icon={Square} size={17} /></button>
        : <button type="submit" className="send-button" aria-label="发送" title="发送" disabled={disabled || !query.trim()}><Icon icon={ArrowUp} size={22} /></button>}
    </div>
  </form>
}

interface LiveTurn {
  sessionId?: string
  historyLength: number
  question: string
  events: CollabEvent[]
  reply: ChatMessage
}

export function ChatPage() {
  const { sessionId } = useParams()
  const { key: locationKey } = useLocation()
  const navigate = useNavigate()
  const { sessions, knowledge } = useWorkspaceResources()
  const sessionPath = sessionId ? `/sessions/${encodeURIComponent(sessionId)}` : null
  const detail = useApi<SessionDetail>(sessionPath)
  const [snapshot, setSnapshot] = useState<SessionDetail>()
  const currentDetail = snapshot?.session.id === sessionId && snapshot ? snapshot : detail.data
  const [query, setQuery] = useState('')
  const [newScope, setNewScope] = useState<string[]>([])
  const [scope, setScope] = useState<{ id: string; ids: string[] }>()
  const selectedIds = sessionId ? (scope?.id === sessionId && scope ? scope.ids : currentDetail?.session.kb_ids ?? []) : newScope
  const scopeAction = useAction()
  const [webSearch, setWebSearch] = useState(false)
  const [tools, setTools] = useState({ sandbox: true, collaboration: false })
  const [drawer, setDrawer] = useState<'sandbox' | 'agents'>()
  const agentsPath = sessionPath + '/agents'
  const agents = useApi<CollabSnapshot>(sessionPath ? agentsPath : null, drawer === 'agents' ? 4000 : undefined)
  const [turn, setTurn] = useState<LiveTurn>()
  const [streaming, setStreaming] = useState(false)
  const [streamError, setStreamError] = useState('')
  const [citation, setCitation] = useState<Citation>()
  const [hitl, setHitl] = useState<HitlRequest>()
  const stream = useRef<{ controller: AbortController; sessionId?: string }>(undefined)
  const messagesEnd = useRef<HTMLDivElement>(null)
  const followStream = useRef(true)
  const activeTurn = turn?.sessionId === sessionId ? turn : undefined
  const live = activeTurn?.events ?? []
  const collaboration = combineAgents(live, agents.data)
  const history = currentDetail?.messages ?? []
  const waiting = Boolean(sessionId && detail.loading && !activeTurn && !currentDetail)
  const welcomeKey = sessionId ? undefined : locationKey

  useEffect(() => () => stream.current?.controller.abort(), [])
  useEffect(() => {
    setDrawer(undefined)
    if (stream.current && stream.current.sessionId === sessionId && sessionId) return
    stream.current?.controller.abort()
    setQuery('')
    setStreamError('')
    setCitation(undefined)
    setHitl(undefined)
    setTurn(undefined)
    followStream.current = true
    if (!sessionId) setNewScope([])
    setSnapshot(current => current?.session.id === sessionId ? current : undefined)
  }, [sessionId, welcomeKey])

  useEffect(() => {
    if (followStream.current) messagesEnd.current?.scrollIntoView({ block: 'end' })
  }, [currentDetail?.messages, activeTurn])

  function updateScope(ids: string[]) {
    if (!sessionId || !sessionPath) {
      setNewScope(ids)
      return
    }
    void scopeAction.run(async () => {
      await api(sessionPath, { method: 'PUT', body: { kb_ids: ids } })
      setScope({ id: sessionId, ids })
    })
  }

  async function sendMessage(text: string) {
    if (!text || stream.current || waiting || detail.error || scopeAction.busy) return
    setStreamError('')
    setQuery('')
    setStreaming(true)
    const controller = new AbortController()
    const run = { controller, sessionId }
    stream.current = run
    followStream.current = true
    setTurn({ sessionId, events: [], historyLength: history.length, question: text, reply: {
      id: 'pending-answer', role: 'assistant', content: '', agent_steps: [],
    } })
    try {
      if (!run.sessionId) {
        const created = await api<Session>('/sessions', { method: 'POST', body: { kb_ids: selectedIds }, signal: controller.signal })
        run.sessionId = created.id
        setTurn(current => current && { ...current, sessionId: created.id })
        setScope({ id: created.id, ids: selectedIds })
        setNewScope([])
        navigate(`/chat/${encodeURIComponent(created.id)}`, { replace: true })
        sessions.refresh()
      }
      await streamChat(run.sessionId, { query: text, kb_ids: selectedIds, enable_web_search: webSearch,
        enable_sandbox: tools.sandbox, enable_collaboration: tools.collaboration, max_steps: 8 }, controller.signal, event => {
        if (event.type === 'error') return
        if (event.type === 'hitl_request') setHitl(event.data)
        if (event.type === 'hitl_resolved') setHitl(current => current?.approval_id === event.data.approval_id ? undefined : current)
        setTurn(current => {
          if (!current) return current
          if (event.type === 'agent_spawned' || event.type === 'agent_status' || event.type === 'agent_message' || event.type === 'agent_completed') {
            return { ...current, events: [...current.events, event] }
          }
          const reply = current.reply
          if (event.type === 'answer_delta') return { ...current, reply: { ...reply, content: reply.content + event.data.delta } }
          if (event.type === 'citation') return { ...current, reply: { ...reply, citations: event.data.citations } }
          if (event.type === 'done') return { ...current, reply: { ...reply, id: event.data.message_id, trace_id: event.data.trace_id, citations: event.data.citations } }
          return { ...current, reply: { ...reply, agent_steps: [...(reply.agent_steps ?? []), event] } }
        })
      })
    } catch (error) {
      if (!controller.signal.aborted) {
        setStreamError(errorMessage(error))
        if (!run.sessionId) {
          setQuery(text)
          setTurn(undefined)
        }
      }
    } finally {
      if (run.sessionId) {
        agents.refresh()
        try {
          const updated = await api<SessionDetail>(`/sessions/${encodeURIComponent(run.sessionId)}`)
          setSnapshot(updated)
          setTurn(current => !current || updated.messages?.some(message => message.id === current.reply.id)
            || (!current.reply.content && !current.reply.agent_steps?.length && (updated.messages?.length ?? 0) > current.historyLength)
            ? undefined : current)
        } catch (error) {
          if (!controller.signal.aborted) setStreamError(current => current || errorMessage(error))
        }
        sessions.refresh()
      }
      if (!run.sessionId && controller.signal.aborted) setTurn(undefined)
      setHitl(undefined)
      setStreaming(false)
      stream.current = undefined
    }
  }

  const messages = history.filter(message => message.role !== 'system')
  if (activeTurn) {
    if (history.length <= activeTurn.historyLength) {
      messages.push({ id: 'pending-question', role: 'user', content: activeTurn.question })
    }
    if (streaming || activeTurn.reply.content || activeTurn.reply.agent_steps?.length) messages.push(activeTurn.reply)
  }

  const welcome = !waiting && messages.length === 0 && !detail.error
  const title = sessions.data?.find(session => session.id === sessionId)?.title ?? currentDetail?.session.title

  return <section className={`chat-page ${welcome ? 'chat-start' : 'chat-thread'}`} aria-label="对话">
    {sessionPath && <header className="chat-title"><h1>{title || '当前会话'}</h1>
      <div className="chat-actions">
        <Button variant="plain" icon={Terminal} onClick={() => setDrawer('sandbox')}>沙箱工作区</Button>
        <Button variant="plain" icon={Network} onClick={() => setDrawer('agents')}>协作子 Agent
          {!!collaboration.runs.length && <span className="extension-tag">{collaboration.runs.length}</span>}
        </Button>
      </div>
    </header>}
    {sessionPath && drawer === 'sandbox' && <SandboxDrawer path={sessionPath + '/sandbox'} onClose={() => setDrawer(undefined)} />}
    {sessionPath && drawer === 'agents' && <Sheet drawer title="协作子 Agent" onClose={() => setDrawer(undefined)}>
      <Notice error>{agents.error && '无法读取协作记录：' + agents.error}</Notice>
      {agents.loading ? '正在读取协作记录…' : <CollabPanel path={agentsPath} data={collaboration} refresh={agents.refresh} />}
    </Sheet>}
    <div className="chat-main">
      {welcome ? <div className="welcome-content">
        <span className="welcome-mark"><Icon icon={Orbit} size={32} /></span>
        <h1>有什么可以帮您？</h1>
        <div className="suggestions">
          {suggestions.map(({ icon, question, detail: description }) => <button type="button" className="suggestion" key={question}
            disabled={streaming || scopeAction.busy} onClick={() => void sendMessage(question)}>
            <span className="suggestion-icon"><Icon icon={icon} size={17} /></span>
            <span><strong>{question}</strong><small>{description}</small></span>
            <Icon icon={ArrowRight} size={16} className="suggestion-arrow" />
          </button>)}
        </div>
      </div> : <div className="conversation-scroll" onScroll={event => {
        const panel = event.currentTarget
        followStream.current = panel.scrollHeight - panel.scrollTop - panel.clientHeight < 80
      }}>
        {waiting && <p className="muted loading-messages" role="status">正在读取会话…</p>}
        <div className="message-list">
          {messages.map(message => <article className={`message message-${message.role}`} key={message.id}>
            {message.role === 'assistant' && <div className="message-author"><span className="message-avatar"><Icon icon={Orbit} size={17} /></span>KnoPilot</div>}
            <div className="message-content">
              {message.role === 'assistant' && <AgentSteps steps={message.agent_steps ?? []} />}
              {message === activeTurn?.reply && live.length > 0 && <CollabPanel path={agentsPath} data={combineAgents(live)} refresh={agents.refresh} />}
              <div className="markdown-body">
                {message.role === 'user' ? message.content : <MessageBody content={message.content} citations={message.citations ?? []} onCitation={setCitation} />}
                {message.id === 'pending-answer' && streaming && !message.content && <span className="typing-indicator" role="status"><i />正在处理</span>}
              </div>
            </div>
          </article>)}
        </div>
        <div ref={messagesEnd} />
      </div>}
      <div className="composer-wrap">
        <Notice error>{streamError || detail.error || knowledge.error || scopeAction.error}</Notice>
        <Composer query={query} setQuery={setQuery} knowledge={knowledge.data ?? []} selectedIds={selectedIds} setScope={updateScope}
          tools={tools} setTools={setTools} webSearch={webSearch} setWebSearch={setWebSearch} streaming={streaming} disabled={waiting || Boolean(detail.error) || scopeAction.busy}
          onSend={() => void sendMessage(query.trim())} onStop={() => stream.current?.controller.abort()} />
      </div>
    </div>
    {citation && <CitationDetails citation={citation} onClose={() => setCitation(undefined)} />}
    {hitl && <HitlSheet key={hitl.approval_id} request={hitl} onResolved={() => setHitl(undefined)} />}
  </section>
}

function HitlSheet({ request, onResolved }: { request: HitlRequest; onResolved: () => void }) {
  const [note, setNote] = useState('')
  const action = useAction()

  function resolve(approved: boolean) {
    void action.run(async () => {
      await api(`/agent/approvals/${encodeURIComponent(request.approval_id)}/resolve`, {
        method: 'POST', body: { approved, note: note.trim() },
      })
      onResolved()
    })
  }

  return <Sheet title="确认工具操作">
    <p className="risk-reason">{request.reason}</p>
    <div className="risk-tool"><span>待执行工具</span><strong>{request.tool_name}</strong></div>
    <Disclosure title="查看执行参数"><Json data={request.args} /></Disclosure>
    <Field label="审批意见（选填）"><textarea rows={3} value={note} onChange={event => setNote(event.target.value)} /></Field>
    <Notice error>{action.error}</Notice>
    <div className="actions end"><Button variant="danger" disabled={action.busy} onClick={() => resolve(false)}>拒绝</Button>
      <Button variant="primary" disabled={action.busy} onClick={() => resolve(true)}>批准执行</Button></div>
  </Sheet>
}
