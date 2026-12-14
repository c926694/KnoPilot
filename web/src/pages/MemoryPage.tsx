import { useState } from 'react'
import type { FormEvent } from 'react'
import { Brain, Lightbulb, Pencil, Plus, Search, Sparkles, Trash2 } from 'lucide-react'
import { api } from '../api/client'
import { useAction, useApi } from '../api/hooks'
import type { Memory, MemoryCategory, MemoryInput } from '../api/types'
import { Button, ConfirmSheet, Empty, Field, Icon, IconButton, Notice, PageHeading, Segmented, Sheet } from '../components/ui'
import { useWorkspaceResources } from '../context/WorkspaceResources'

const categories: readonly (readonly [MemoryCategory | 'all', string])[] = [
  ['all', '全部'], ['preference', '喜好'], ['fact', '事实'], ['profile', '画像'], ['habit', '习惯'],
]

const categoryNames: Record<MemoryCategory, string> = {
  preference: '喜好', fact: '事实', profile: '画像', habit: '习惯',
}

export function MemoryPage() {
  const [category, setCategory] = useState<MemoryCategory | 'all'>('all')
  const [query, setQuery] = useState('')
  const path = `/memories?${category === 'all' ? '' : `category=${encodeURIComponent(category)}&`}${query ? `query=${encodeURIComponent(query)}` : ''}`
  const memories = useApi<Memory[]>(path)
  const { sessions } = useWorkspaceResources()
  const [editing, setEditing] = useState<Memory | null | undefined>()
  const [deleting, setDeleting] = useState<Memory>()
  const [sessionId, setSessionId] = useState('')
  const [extracting, setExtracting] = useState(false)
  const action = useAction()

  async function saveMemory(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (editing === undefined) return
    const form = new FormData(event.currentTarget)
    const body: MemoryInput = {
      category: String(form.get('category')) as MemoryCategory,
      topic: String(form.get('topic')).trim(),
      content: String(form.get('content')).trim(),
    }
    await action.run(async () => {
      if (editing) await api(`/memories/${encodeURIComponent(editing.id)}`, { method: 'PUT', body })
      else await api('/memories', { method: 'POST', body })
      setEditing(undefined)
      memories.refresh()
    })
  }

  async function deleteMemory() {
    if (!deleting) return
    await api(`/memories/${encodeURIComponent(deleting.id)}`, { method: 'DELETE' })
    setDeleting(undefined)
    memories.refresh()
  }

  async function extractMemories() {
    if (!sessionId) return
    await action.run(async () => {
      await api(`/sessions/${encodeURIComponent(sessionId)}/extract-memories`, { method: 'POST' })
      setSessionId('')
      setExtracting(true)
    })
  }

  return <section className="page-content">
    <PageHeading title="长期记忆" actions={<Button variant="primary" icon={Plus} onClick={() => { action.clearError(); setEditing(null) }}>新增记忆</Button>}>
      管理跨会话保留的喜好、事实与习惯
    </PageHeading>
    <div className="memory-toolbar">
      <Segmented label="记忆分类" value={category} options={categories} onChange={setCategory} />
      <label className="search-field"><Icon icon={Search} size={17} /><span className="visually-hidden">搜索记忆</span><input value={query} onChange={event => setQuery(event.target.value)} placeholder="搜索记忆内容" /></label>
    </div>
    <div className="extract-panel card">
      <span className="extract-icon"><Icon icon={Sparkles} size={21} /></span>
      <div className="extract-copy"><strong>从会话提炼记忆</strong><span>选择一段对话，提取可供后续会话使用的信息。</span></div>
      <select aria-label="选择会话" value={sessionId} onChange={event => { setSessionId(event.target.value); setExtracting(false) }}>
        <option value="">选择会话</option>
        {(sessions.data ?? []).map(session => <option key={session.id} value={session.id}>{session.title || '新对话'}</option>)}
      </select>
      <Button icon={Lightbulb} disabled={!sessionId || action.busy} onClick={() => void extractMemories()}>提炼记忆</Button>
    </div>
    <Notice>{extracting && '已提交记忆提炼任务。'}</Notice>
    <Notice error>{memories.error || sessions.error || action.error}</Notice>
    {memories.loading && <p className="muted">正在读取记忆…</p>}
    {!memories.loading && memories.data?.length === 0 && <Empty icon={Brain} title="没有匹配的记忆">
      新增一条记忆，或从已有会话中提炼信息。
    </Empty>}
    <div className="memory-list">
      {(memories.data ?? []).map(memory => <article className="memory-card card" key={memory.id}>
        <div className="memory-card-heading"><div><span className={`category-pill category-${memory.category}`}>{categoryNames[memory.category]}</span>
          <h2>{memory.topic}</h2></div><div className="actions compact-actions">
            <IconButton label={`编辑 ${memory.topic}`} icon={Pencil} onClick={() => { action.clearError(); setEditing(memory) }} />
            <IconButton label={`删除 ${memory.topic}`} icon={Trash2} onClick={() => setDeleting(memory)} />
          </div></div>
        <p>{memory.content}</p>
        {memory.source_session_id && <small>来源会话：{memory.source_session_id}</small>}
      </article>)}
    </div>

    {editing !== undefined && <Sheet title={editing ? '编辑记忆' : '新增记忆'} onClose={() => setEditing(undefined)}>
      <form className="stack" onSubmit={event => void saveMemory(event)}>
        <Field label="分类"><select name="category" defaultValue={editing?.category ?? 'preference'}>
          {Object.entries(categoryNames).map(([key, name]) => <option key={key} value={key}>{name}</option>)}
        </select></Field>
        <Field label="主题"><input name="topic" required defaultValue={editing?.topic ?? ''} placeholder="例如回复风格" /></Field>
        <Field label="记忆内容"><textarea name="content" rows={5} required defaultValue={editing?.content ?? ''} /></Field>
        <Notice error>{action.error}</Notice>
        <div className="actions end"><Button onClick={() => setEditing(undefined)}>取消</Button><Button variant="primary" type="submit" disabled={action.busy}>保存记忆</Button></div>
      </form>
    </Sheet>}
    {deleting && <ConfirmSheet title="删除记忆" onClose={() => setDeleting(undefined)} onConfirm={deleteMemory}>
      确认删除“{deleting.topic}”这条长期记忆？
    </ConfirmSheet>}
  </section>
}
