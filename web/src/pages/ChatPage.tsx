import { useEffect, useMemo, useRef, useState } from 'react'
import type { FormEvent } from 'react'
import ReactMarkdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import { Bot, Check, ChevronDown, CircleStop, Globe2, LibraryBig, MessageSquarePlus, MessagesSquare, Send, Sparkles, Trash2, UserRound, X } from 'lucide-react'
import { api, errorMessage, streamChat } from '../api/client'
import { useApi } from '../api/hooks'
import type { AgentStep, ChatMessage, Citation, HitlRequest, KnowledgeBase, Session, SessionDetail, StreamEvent } from '../api/types'
import { Button, ChoiceList, ConfirmSheet, Disclosure, Empty, Icon, IconButton, Json, Notice, Toggle } from '../components/ui'

const visibleStepTypes = new Set(['thinking', 'tool_call', 'tool_result', 'compaction', 'hitl_request', 'hitl_resolved'])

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
  if (step.type === 'tool_call') return <div className="step-detail"><strong>{step.data.tool_name}</strong><Json data={step.data.args} /></div>
  if (step.type === 'tool_result') return <div className="step-detail">
    <span className={`result-pill ${step.data.success ? 'is-success' : 'is-failure'}`}><Icon icon={step.data.success ? Check : X} size={14} />{step.data.success ? '执行成功' : '执行失败'}</span>
    <span className="muted">耗时 {step.data.duration_ms} ms</span>
    <Disclosure title="查看工具结果"><Json data={step.data.output ?? step.data.data} /></Disclosure>
  </div>
  if (step.type === 'compaction') return <div className="step-detail"><p>{step.data.summary}</p><small>上下文 Token {step.data.tokens_before} → {step.data.tokens_after} · 消息 {step.data.messages_before} → {step.data.messages_after}</small></div>
  if (step.type === 'hitl_request') return <p>需要确认后继续执行 {step.data.tool_name}。</p>
  if (step.type === 'hitl_resolved') return <p>{step.data.approved ? '已批准' : '已拒绝'}{step.data.note ? ` · ${step.data.note}` : ''}</p>
  return null
}

function AgentSteps({ steps }: { steps: AgentStep[] }) {
  const validSteps = steps.filter(step => visibleStepTypes.has(step.type))
  if (validSteps.length === 0) return null
  return <details className="agent-steps" open>
    <summary><Icon icon={Sparkles} size={16} /><span>Agent 推理过程</span><small>{validSteps.length} 步</small><Icon icon={ChevronDown} size={16} className="disclosure-arrow" /></summary>
    <div className="agent-step-list">{validSteps.map((step, index) => <article className="agent-step" key={`${step.type}-${index}`}>
      <div className="agent-step-heading"><span className={`step-dot step-${step.type}`} /><strong>{stepTitle(step)}</strong>
        {step.type === 'tool_result' && <small>{step.data.duration_ms} ms</small>}</div>
      <StepContent step={step} />
    </article>)}</div>
  </details>
}

function MessageBody({ content, citations, onCitation }: {
  content: string; citations: Citation[]; onCitation: (citation: Citation) => void
}) {
  const citationMap = useMemo(() => new Map(citations.map(citation => [citation.index, citation])), [citations])
  const markdown = content.replace(/(^|[^\w\]])\[(\d+)\](?!\()/g, '$1[$2](#citation-$2)')
  return <ReactMarkdown remarkPlugins={[remarkGfm]} components={{
    a: ({ href, children }) => {
      if (href?.startsWith('#citation-')) {
        const citation = citationMap.get(Number(href.slice('#citation-'.length)))
        return citation ? <button type="button" className="citation-chip" onClick={() => onCitation(citation)}>[{children}]</button> : <span>[{children}]</span>
      }
      return <a href={href} target="_blank" rel="noreferrer">{children}</a>
    },
  }}>{markdown}</ReactMarkdown>
}

function CitationDetails({ citation }: { citation: Citation }) {
  const before = citation.snippet.slice(0, Math.max(0, citation.start_offset))
  const selected = citation.snippet.slice(Math.max(0, citation.start_offset), Math.max(0, citation.end_offset))
  const after = citation.snippet.slice(Math.max(0, citation.end_offset))
  const hasAbsoluteOffsets = citation.start_offset <= citation.snippet.length && citation.end_offset <= citation.snippet.length
  return <div className="citation-details">
    <div className="citation-meta"><span>{citation.kb_name}</span><span>{citation.doc_name}</span>
      {citation.heading_path && <span>{citation.heading_path}</span>}{citation.page_num > 0 && <span>第 {citation.page_num} 页</span>}
      <span>相关性 {(citation.score * 100).toFixed(1)}%</span><span>偏移 {citation.start_offset}–{citation.end_offset}</span></div>
    <div className="citation-excerpt">{hasAbsoluteOffsets ? <>{before}<mark>{selected}</mark>{after}</> : <mark>{citation.snippet}</mark>}</div>
  </div>
}

export function ChatPage() {
  const sessions = useApi<Session[]>('/sessions')
  const knowledge = useApi<KnowledgeBase[]>('/kbs')
  const [sessionId, setSessionId] = useState('')
  const detail = useApi<SessionDetail>(sessionId ? `/sessions/${encodeURIComponent(sessionId)}` : null)
  const [query, setQuery] = useState('')
  const [selectedKbIds, setSelectedKbIds] = useState<string[]>([])
  const [webSearch, setWebSearch] = useState(false)
  const [draft, setDraft] = useState<ChatMessage | null>(null)
  const [pendingQuestion, setPendingQuestion] = useState('')
  const [streaming, setStreaming] = useState(false)
  const [streamError, setStreamError] = useState('')
  const [citation, setCitation] = useState<Citation>()
  const [hitl, setHitl] = useState<HitlRequest>()
  const [approvalNote, setApprovalNote] = useState('')
  const [deleting, setDeleting] = useState<Session>()
  const abortRef = useRef<AbortController | undefined>(undefined)
  const messagesEnd = useRef<HTMLDivElement>(null)

  useEffect(() => {
    if (!sessionId && sessions.data?.length) setSessionId(sessions.data[0].id)
  }, [sessionId, sessions.data])

  useEffect(() => {
    setSelectedKbIds(detail.data?.session.kb_ids ?? [])
  }, [detail.data?.session.id, detail.data?.session.kb_ids])

  useEffect(() => {
    messagesEnd.current?.scrollIntoView({ behavior: 'smooth', block: 'end' })
  }, [detail.data?.messages, draft?.content, draft?.agent_steps])

  async function newSession() {
    setStreamError('')
    abortRef.current?.abort()
    setDraft(null)
    setPendingQuestion('')
    try {
      const session = await api<Session>('/sessions', { method: 'POST', body: { title: '新会话', kb_ids: selectedKbIds } })
      setSessionId(session.id)
      sessions.refresh()
    } catch (error) {
      setStreamError(errorMessage(error))
    }
  }

  async function updateKnowledgeScope(ids: string[]) {
    setSelectedKbIds(ids)
    if (sessionId) await api(`/sessions/${encodeURIComponent(sessionId)}`, { method: 'PUT', body: { kb_ids: ids } })
  }

  async function deleteSession() {
    if (!deleting) return
    await api(`/sessions/${encodeURIComponent(deleting.id)}`, { method: 'DELETE' })
    setDeleting(undefined)
    if (sessionId === deleting.id) setSessionId('')
    sessions.refresh()
  }

  function applyEvent(event: StreamEvent) {
    if (event.type === 'hitl_request') {
      setHitl(event.data)
      setApprovalNote('')
      setDraft(current => current ? { ...current, agent_steps: [...(current.agent_steps ?? []), event] } : current)
    } else if (event.type === 'citation') {
      setDraft(current => current ? { ...current, citations: event.data.citations } : current)
    } else if (event.type === 'answer_delta') {
      setDraft(current => current ? { ...current, content: current.content + event.data.delta } : current)
    } else if (event.type === 'done') {
      setDraft(current => current ? { ...current, id: event.data.message_id, trace_id: event.data.trace_id, citations: event.data.citations } : current)
    } else if (event.type === 'thinking' || event.type === 'tool_call' || event.type === 'tool_result' || event.type === 'compaction' || event.type === 'hitl_resolved') {
      setDraft(current => current ? { ...current, agent_steps: [...(current.agent_steps ?? []), event] } : current)
    }
  }

  async function sendMessage(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const text = query.trim()
    if (!text || streaming) return
    setStreamError('')
    setQuery('')
    setStreaming(true)
    const controller = new AbortController()
    abortRef.current = controller
    try {
      let targetSession = sessionId
      if (!targetSession) {
        const created = await api<Session>('/sessions', { method: 'POST', body: { title: text.slice(0, 48), kb_ids: selectedKbIds } })
        targetSession = created.id
        setSessionId(created.id)
        sessions.refresh()
      }
      setPendingQuestion(text)
      setDraft({ id: `draft-${Date.now()}`, role: 'assistant', content: '', agent_steps: [] })
      await api(`/sessions/${encodeURIComponent(targetSession)}`, { method: 'PUT', body: { kb_ids: selectedKbIds } })
      await streamChat(targetSession, { query: text, kb_ids: selectedKbIds, enable_web_search: webSearch, max_steps: 8 }, controller.signal, applyEvent)
      setDraft(null)
      setPendingQuestion('')
      detail.refresh()
      sessions.refresh()
    } catch (error) {
      if (!controller.signal.aborted) setStreamError(errorMessage(error))
    } finally {
      if (controller.signal.aborted) {
        setDraft(null)
        setPendingQuestion('')
      }
      setStreaming(false)
      abortRef.current = undefined
    }
  }

  async function resolveApproval(approved: boolean) {
    if (!hitl) return
    await api(`/agent/approvals/${encodeURIComponent(hitl.approval_id)}/resolve`, {
      method: 'POST', body: { approved, note: approvalNote },
    })
    setHitl(undefined)
  }

  const messages = [...(detail.data?.messages ?? []), ...(pendingQuestion ? [{ id: 'pending-question', role: 'user' as const, content: pendingQuestion }] : []), ...(draft ? [draft] : [])]
  const activeSession = sessions.data?.find(item => item.id === sessionId)

  return <section className="chat-workspace">
    <aside className="session-panel">
      <div className="session-heading"><div><span className="eyebrow">工作区</span><h1>对话</h1></div>
        <IconButton label="新建会话" icon={MessageSquarePlus} onClick={() => void newSession()} /></div>
      <Button className="new-session-button" variant="secondary" icon={MessageSquarePlus} onClick={() => void newSession()}>新建会话</Button>
      <div className="session-list" aria-label="会话列表">
        {(sessions.data ?? []).map(session => <div className={`session-row ${session.id === sessionId ? 'is-current' : ''}`} key={session.id}>
          <button type="button" onClick={() => { abortRef.current?.abort(); setDraft(null); setPendingQuestion(''); setSessionId(session.id); setStreamError('') }}><Icon icon={MessagesSquare} size={16} /><span>{session.title || '新会话'}</span></button>
          <IconButton label={`删除会话 ${session.title || '新会话'}`} icon={Trash2} onClick={() => setDeleting(session)} />
        </div>)}
        {!sessions.loading && sessions.data?.length === 0 && <p className="muted session-empty">开始新会话后，记录会保存在这里。</p>}
      </div>
      <div className="chat-scope">
        <ChoiceList label="知识库范围" options={(knowledge.data ?? []).map(item => ({ id: item.id, name: item.name }))}
          value={selectedKbIds} onChange={ids => { void updateKnowledgeScope(ids) }} />
        <Toggle label="联网搜索" checked={webSearch} onChange={setWebSearch} />
      </div>
    </aside>
    <div className="conversation-panel">
      <header className="conversation-toolbar glass"><div><span className="eyebrow">当前会话</span><strong>{activeSession?.title || '新会话'}</strong></div>
        <span className="scope-summary"><Icon icon={LibraryBig} size={15} />{selectedKbIds.length ? `${selectedKbIds.length} 个知识库` : '未选择知识库'}</span></header>
      <div className="conversation-scroll">
        {!sessionId && <Empty icon={Bot} title="开始一段新对话">从左侧选择知识库范围，然后输入问题。</Empty>}
        {detail.loading && sessionId && <p className="muted loading-messages">正在读取会话…</p>}
        {sessionId && !detail.loading && messages.length === 0 && <div className="chat-welcome"><span className="welcome-icon"><Icon icon={Sparkles} size={24} /></span><h2>有什么可以帮你查找？</h2><p>回答会附带来源引用，并展示每一步检索与工具执行过程。</p></div>}
        <div className="message-list">
          {messages.map((message, index) => <article className={`message message-${message.role}`} key={message.id || index}>
            <span className="message-avatar"><Icon icon={message.role === 'user' ? UserRound : Bot} size={17} /></span>
            <div className="message-content">
              <div className="message-author">{message.role === 'user' ? '你' : 'KnoPilot'}{message.trace_id && <small>Trace {message.trace_id}</small>}</div>
              {message.role === 'assistant' && <AgentSteps steps={message.agent_steps ?? []} />}
              <div className="markdown-body"><MessageBody content={message.content} citations={message.citations ?? []} onCitation={setCitation} />
                {message.id.startsWith('draft-') && streaming && !message.content && <span className="typing-indicator"><i /><i /><i />正在思考</span>}
              </div>
            </div>
          </article>)}
        </div>
        <div ref={messagesEnd} />
      </div>
      <div className="composer-wrap">
        <Notice error>{streamError || detail.error}</Notice>
        <form className="composer card" onSubmit={event => void sendMessage(event)}>
          <label className="visually-hidden" htmlFor="chat-query">输入问题</label>
          <textarea id="chat-query" rows={2} value={query} onChange={event => setQuery(event.target.value)} placeholder="向 KnoPilot 提问…"
            onKeyDown={event => { if (event.key === 'Enter' && !event.shiftKey) { event.preventDefault(); event.currentTarget.form?.requestSubmit() } }} />
          <div className="composer-footer"><span><Icon icon={webSearch ? Globe2 : LibraryBig} size={15} />{webSearch ? '联网搜索已开启' : `${selectedKbIds.length} 个知识库范围`}</span>
            {streaming ? <Button variant="danger" icon={CircleStop} onClick={() => abortRef.current?.abort()}>停止生成</Button>
              : <Button variant="primary" icon={Send} type="submit" disabled={!query.trim()}>发送</Button>}
          </div>
        </form>
      </div>
    </div>

    {citation && <aside className="citation-drawer" aria-label="引用原文"><header className="drawer-heading glass"><div><span className="eyebrow">引用来源</span><h2>{citation.doc_name}</h2></div>
      <IconButton label="关闭引用抽屉" icon={X} onClick={() => setCitation(undefined)} /></header><CitationDetails citation={citation} /></aside>}

    {hitl && <HitlSheet request={hitl} note={approvalNote} setNote={setApprovalNote} onResolve={resolveApproval} onClose={() => void resolveApproval(false)} />}
    {deleting && <ConfirmSheet title="删除会话" onClose={() => setDeleting(undefined)} onConfirm={deleteSession}>
      确认删除“{deleting.title || '新会话'}”及其中的消息？
    </ConfirmSheet>}
  </section>
}

function HitlSheet({ request, note, setNote, onResolve, onClose }: {
  request: HitlRequest; note: string; setNote: (value: string) => void; onResolve: (approved: boolean) => Promise<void>; onClose: () => void
}) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  async function resolve(approved: boolean) {
    setBusy(true)
    setError('')
    try {
      await onResolve(approved)
    } catch (failure) {
      setError(errorMessage(failure))
    } finally {
      setBusy(false)
    }
  }
  return <div className="hitl-overlay"><section className="hitl-sheet" role="dialog" aria-modal="true" aria-labelledby="hitl-title">
    <header className="sheet-heading glass"><div><span className="eyebrow">需要人工确认</span><h2 id="hitl-title">高风险操作审批</h2></div><IconButton label="拒绝并关闭" icon={X} disabled={busy} onClick={onClose} /></header>
    <div className="sheet-body"><p className="risk-reason">{request.reason}</p><div className="risk-tool"><span>待执行工具</span><strong>{request.tool_name}</strong></div>
      <div className="risk-arguments"><strong>执行参数</strong><Json data={request.args} /></div>
      <label className="field-label"><span>审批备注（选填）</span><textarea rows={3} value={note} onChange={event => setNote(event.target.value)} /></label>
      <Notice error>{error}</Notice><div className="actions end"><Button variant="danger" disabled={busy} onClick={() => void resolve(false)}>拒绝</Button>
        <Button variant="primary" disabled={busy} onClick={() => void resolve(true)}>{busy ? '正在处理…' : '批准执行'}</Button></div>
    </div>
  </section></div>
}
