import { useEffect, useRef, useState } from 'react'
import type { FormEvent } from 'react'
import { Link, useParams, useSearchParams } from 'react-router'
import { AlertCircle, ArrowLeft, Check, CircleDashed, FileText, LibraryBig, LoaderCircle, Pencil, Plus, RotateCcw, Search, Settings2, Trash2, UploadCloud } from 'lucide-react'
import { api } from '../api/client'
import { useAction, useApi } from '../api/hooks'
import type { Chunk, DocumentStatus, KnowledgeBase, KnowledgeConfig, KnowledgeDocument } from '../api/types'
import { WikiWorkspace } from '../components/WikiWorkspace'
import { RetrievalTest } from '../components/RetrievalTest'
import { Button, ConfirmSheet, Empty, Field, Icon, IconButton, Notice, PageHeading, Segmented, Sheet, Toggle } from '../components/ui'
import { useWorkspaceResources } from '../context/WorkspaceResources'

const emptyConfig: KnowledgeConfig = {
  name: '', description: '', visibility: 'tenant', parent_chunk_size: 1200, chunk_size: 400,
  chunk_overlap: 80, embedding_model: '', vector_weight: 0.65, keyword_weight: 0.35,
  rerank_enabled: true, rerank_top_k: 6, score_threshold: 0.05,
}

const statusLabels = {
  pending: ['等待处理', CircleDashed], parsing: ['正在解析', LoaderCircle],
  chunking: ['正在分片', LoaderCircle], embedding: ['正在生成向量', LoaderCircle],
  ready: ['已就绪', Check], failed: ['处理失败', AlertCircle],
} satisfies Record<DocumentStatus, [string, typeof CircleDashed]>

function bytes(value: number) {
  if (value < 1024) return `${value} B`
  if (value < 1024 * 1024) return `${(value / 1024).toFixed(1)} KB`
  return `${(value / 1024 / 1024).toFixed(1)} MB`
}

function KnowledgeTags({ config }: { config: KnowledgeConfig }) {
  return <div className="knowledge-tags">
    <span>分块 {config.parent_chunk_size} / {config.chunk_size}</span>
    <span>向量 / 关键词 {config.vector_weight} / {config.keyword_weight}</span>
    <span title={config.embedding_model}>{config.embedding_model || '默认 Embedding'}</span>
  </div>
}

function KnowledgeForm({ item, onSaved, onCancel }: { item?: KnowledgeBase; onSaved: () => void; onCancel?: () => void }) {
  const config = item ?? emptyConfig
  const [rerank, setRerank] = useState(config.rerank_enabled)
  const [saved, setSaved] = useState(false)
  const action = useAction()

  function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    setSaved(false)
    const form = new FormData(event.currentTarget)
    const body: KnowledgeConfig = {
      name: String(form.get('name')).trim(),
      description: String(form.get('description')),
      visibility: form.get('visibility') as KnowledgeConfig['visibility'],
      parent_chunk_size: Number(form.get('parent_chunk_size')),
      chunk_size: Number(form.get('chunk_size')),
      chunk_overlap: Number(form.get('chunk_overlap')),
      embedding_model: String(form.get('embedding_model')).trim(),
      vector_weight: Number(form.get('vector_weight')),
      keyword_weight: Number(form.get('keyword_weight')),
      rerank_enabled: rerank,
      rerank_top_k: Number(form.get('rerank_top_k')),
      score_threshold: Number(form.get('score_threshold')),
    }
    void action.run(async () => {
      await api(item ? `/kbs/${encodeURIComponent(item.id)}` : '/kbs', { method: item ? 'PUT' : 'POST', body })
      setSaved(true)
      onSaved()
    })
  }

  return <form className="stack knowledge-form" onSubmit={save} onChange={() => setSaved(false)}>
    <Field label="名称"><input name="name" required defaultValue={config.name} /></Field>
    <Field label="描述"><textarea name="description" rows={3} defaultValue={config.description} /></Field>
    <Field label="可见范围"><select name="visibility" defaultValue={config.visibility}>
      <option value="tenant">工作空间共享</option><option value="private">仅自己可见</option>
    </select></Field>
    <div className="field-pair">
      <Field label="父分块大小"><input name="parent_chunk_size" type="number" min={1} required defaultValue={config.parent_chunk_size} /></Field>
      <Field label="子分块大小"><input name="chunk_size" type="number" min={1} required defaultValue={config.chunk_size} /></Field>
    </div>
    <div className="field-pair">
      <Field label="分块重叠"><input name="chunk_overlap" type="number" min={0} required defaultValue={config.chunk_overlap} /></Field>
      <Field label="Embedding 模型"><input name="embedding_model" defaultValue={config.embedding_model} placeholder="使用租户默认模型" /></Field>
    </div>
    <div className="field-pair">
      <Field label="向量权重"><input name="vector_weight" type="number" min={0} max={1} step="any" required defaultValue={config.vector_weight} /></Field>
      <Field label="关键词权重"><input name="keyword_weight" type="number" min={0} max={1} step="any" required defaultValue={config.keyword_weight} /></Field>
    </div>
    <Toggle label="启用 Rerank" checked={rerank} onChange={setRerank} />
    <div className="field-pair">
      <Field label="Rerank Top-K"><input name="rerank_top_k" type="number" min={1} required defaultValue={config.rerank_top_k} /></Field>
      <Field label="分数阈值"><input name="score_threshold" type="number" min={0} max={1} step="any" required defaultValue={config.score_threshold} /></Field>
    </div>
    <Notice error>{action.error}</Notice><Notice>{saved && '已保存知识库配置。'}</Notice>
    <div className="actions end">
      {onCancel && <Button onClick={onCancel}>取消</Button>}
      <Button type="submit" variant="primary" disabled={action.busy}>{item ? '保存配置' : '创建知识库'}</Button>
    </div>
  </form>
}

export function KnowledgePage() {
  const { kbId } = useParams()
  const { knowledge } = useWorkspaceResources()
  const [query, setQuery] = useState('')
  const [sort, setSort] = useState<'updated' | 'name'>('updated')
  const [creating, setCreating] = useState(false)
  const [deleting, setDeleting] = useState<KnowledgeBase>()
  const selected = knowledge.data?.find(item => item.id === kbId)
  const term = query.trim().toLocaleLowerCase()
  const visible = (knowledge.data ?? []).filter(item => `${item.name} ${item.description}`.toLocaleLowerCase().includes(term))
    .sort((a, b) => sort === 'name' ? a.name.localeCompare(b.name, 'zh-CN') : Date.parse(b.updated_at) - Date.parse(a.updated_at))

  if (kbId) return <section className="page-content">
    <Link className="breadcrumb" to="/knowledge"><Icon icon={ArrowLeft} size={16} />返回知识库列表</Link>
    <Notice error>{knowledge.error}</Notice>
    {knowledge.loading && <p className="muted" role="status">正在读取知识库…</p>}
    {selected ? <KnowledgeDetail key={kbId} item={selected} /> : !knowledge.loading && !knowledge.error && <Empty icon={LibraryBig} title="找不到该知识库" />}
  </section>

  return <section className="page-content">
    <PageHeading title="知识库" actions={<div className="knowledge-controls">
      <label className="search-field"><Icon icon={Search} size={17} /><input type="search" aria-label="搜索知识库" placeholder="搜索知识库" value={query} onChange={event => setQuery(event.target.value)} /></label>
      <select aria-label="知识库排序" value={sort} onChange={event => setSort(event.target.value as typeof sort)}>
        <option value="updated">按更新时间</option><option value="name">按名称</option>
      </select>
      <Button variant="primary" icon={Plus} onClick={() => setCreating(true)}>新建知识库</Button>
    </div>}>为对话管理可检索的文档与资料。</PageHeading>
    <Notice error>{knowledge.error}</Notice>
    {knowledge.loading && <p className="muted" role="status">正在读取知识库…</p>}
    {!knowledge.loading && !knowledge.error && !visible.length && <Empty icon={LibraryBig} title={term ? '没有匹配的知识库' : '还没有知识库'}>
      {term ? '试试其他名称或关键词。' : '创建知识库后即可上传资料。'}
    </Empty>}
    <div className="knowledge-grid">
      {visible.map(item => <article className="knowledge-card card" key={item.id}>
        <div className="knowledge-card-top"><span className="knowledge-card-icon"><Icon icon={LibraryBig} size={22} /></span>
          <div className="knowledge-card-actions">
            <Link to={`/knowledge/${encodeURIComponent(item.id)}?tab=config`} className="button button--plain icon-button" aria-label={`设置 ${item.name}`} title="知识库配置"><Icon icon={Settings2} size={17} /></Link>
            <IconButton label={`删除 ${item.name}`} icon={Trash2} onClick={() => setDeleting(item)} />
          </div>
        </div>
        <Link className="knowledge-card-link" to={`/knowledge/${encodeURIComponent(item.id)}`}><h2>{item.name}</h2></Link>
        <p className="knowledge-description">{item.description || '暂无描述'}</p>
        <KnowledgeTags config={item} />
        <p className="knowledge-count">{item.document_count ?? 0} 份文档 · {item.chunk_count ?? 0} 个分片</p>
      </article>)}
    </div>
    {creating && <Sheet title="新建知识库" onClose={() => setCreating(false)}>
      <KnowledgeForm onCancel={() => setCreating(false)} onSaved={() => { knowledge.refresh(); setCreating(false) }} />
    </Sheet>}
    {deleting && <ConfirmSheet title="删除知识库" onClose={() => setDeleting(undefined)} onConfirm={async () => {
      await api(`/kbs/${encodeURIComponent(deleting.id)}`, { method: 'DELETE' })
      setDeleting(undefined)
      knowledge.refresh()
    }}>确认删除“{deleting.name}”及其中的文档和分片？</ConfirmSheet>}
  </section>
}

const detailTabs = [
  ['documents', '文档管理'], ['retrieval', '检索测试'], ['config', '知识库配置'], ['wiki', 'Wiki 协同'],
] as const

function KnowledgeDetail({ item }: { item: KnowledgeBase }) {
  const { knowledge } = useWorkspaceResources()
  const [params, setParams] = useSearchParams()
  const tab = detailTabs.find(([value]) => value === params.get('tab'))?.[0] ?? 'documents'
  const docsPath = `/kbs/${encodeURIComponent(item.id)}/documents`
  const documents = useApi<KnowledgeDocument[]>(docsPath)
  const processing = (documents.data ?? []).some(document => document.status !== 'ready' && document.status !== 'failed')

  useEffect(() => {
    if (processing) {
      const timer = window.setInterval(documents.refresh, 2000)
      return () => window.clearInterval(timer)
    }
    if (documents.data) knowledge.refresh()
  }, [processing, documents.data, documents.refresh, knowledge.refresh])

  return <>
    <PageHeading title={item.name}>{item.description}</PageHeading>
    <KnowledgeTags config={item} />
    <div className="knowledge-tabs"><Segmented label="知识库详情" options={detailTabs} value={tab} onChange={value => {
      setParams(value === 'documents' ? {} : { tab: value }, { preventScrollReset: true })
    }} /></div>
    {tab === 'documents' && <DocumentManager docsPath={docsPath} documents={documents} refreshKnowledge={knowledge.refresh} />}
    {tab === 'retrieval' && <RetrievalTest knowledge={item} documents={documents.data ?? []} />}
    {tab === 'wiki' && <WikiWorkspace key={item.id} kbId={item.id} documents={documents.data ?? []} />}
    {tab === 'config' && <section className="knowledge-config card"><KnowledgeForm item={item} onSaved={knowledge.refresh} /></section>}
  </>
}

function DocumentManager({ docsPath, documents, refreshKnowledge }: {
  docsPath: string; documents: ReturnType<typeof useApi<KnowledgeDocument[]>>; refreshKnowledge: () => void
}) {
  const [deleting, setDeleting] = useState<KnowledgeDocument>()
  const [viewing, setViewing] = useState<KnowledgeDocument>()
  const [overwrite, setOverwrite] = useState(false)
  const [dragging, setDragging] = useState(false)
  const filePicker = useRef<HTMLInputElement>(null)
  const action = useAction()

  function uploadFiles(files: File[]) {
    if (!files.length || action.busy) return
    void action.run(async () => {
      try {
        for (const file of files) {
          const body = new FormData()
          body.append('file', file)
          await api(`${docsPath}/upload${overwrite ? '?overwrite=true' : ''}`, { method: 'POST', body })
        }
      } finally {
        documents.refresh()
        refreshKnowledge()
      }
    })
  }

  return <section className="document-panel">
    <input ref={filePicker} type="file" hidden multiple accept=".md,.markdown,.txt,.html,.htm,.csv,.xlsx,.xls,.docx,.pdf"
      onChange={event => { uploadFiles(Array.from(event.target.files ?? [])); event.target.value = '' }} />
    <div className="upload-target" data-dragging={dragging}
      onDragOver={event => { event.preventDefault(); setDragging(true) }}
      onDragLeave={event => {
        if (!(event.relatedTarget instanceof Node) || !event.currentTarget.contains(event.relatedTarget)) setDragging(false)
      }}
      onDrop={event => { event.preventDefault(); setDragging(false); uploadFiles(Array.from(event.dataTransfer.files)) }}>
      <button className="upload-dropzone" type="button" disabled={action.busy} onClick={() => filePicker.current?.click()}>
        <span className="knowledge-card-icon"><Icon icon={UploadCloud} size={25} /></span>
        <strong>拖放文档，或点击选择文件</strong><small>支持 MD、TXT、HTML、CSV、XLSX、DOCX、PDF，单个文件最大 32 MiB</small>
      </button>
    </div>
    <div className="document-list-heading section-heading"><h2>文档</h2><Toggle label="覆盖已有文档" checked={overwrite} onChange={setOverwrite} disabled={action.busy} /></div>
    <Notice error>{documents.error || action.error}</Notice>
    {documents.loading && <p className="muted" role="status">正在读取文档…</p>}
    {!documents.loading && !documents.error && !documents.data?.length && <p className="muted document-empty">上传文档后可查看处理进度。</p>}
    <div className="document-list">
      {(documents.data ?? []).map(document => {
        const [label, glyph] = statusLabels[document.status]
        return <article className="document-row" key={document.id}>
          <span className="document-icon"><Icon icon={FileText} /></span>
          <div className="document-main"><strong>{document.filename}</strong>
            <small>{document.file_ext.replace(/^\./, '').toUpperCase()} · {bytes(document.file_size)}{document.page_count > 0 ? ` · ${document.page_count} 页` : ''}</small>
            {document.status === 'failed' && document.error_message && <p className="error-detail">{document.error_message}</p>}
          </div>
          <span className={`status-badge status-${document.status}`}><Icon icon={glyph} size={15} />{label}</span>
          <div className="document-actions">
            {document.status === 'ready' && <Button variant="plain" onClick={() => setViewing(document)}>查看分片</Button>}
            {document.status === 'failed' && <IconButton label="重试入库" icon={RotateCcw} disabled={action.busy} onClick={() => void action.run(async () => {
              await api(`/documents/${encodeURIComponent(document.id)}/retry`, { method: 'POST' })
              documents.refresh()
            })} />}
            <IconButton label={`删除 ${document.filename}`} icon={Trash2} disabled={action.busy} onClick={() => setDeleting(document)} />
          </div>
        </article>
      })}
    </div>
    {deleting && <ConfirmSheet title="删除文档" onClose={() => setDeleting(undefined)} onConfirm={async () => {
      await api(`/documents/${encodeURIComponent(deleting.id)}`, { method: 'DELETE' })
      setDeleting(undefined)
      documents.refresh()
      refreshKnowledge()
    }}>确认删除“{deleting.filename}”及其分片？</ConfirmSheet>}
    {viewing && <ChunkDrawer document={viewing} onClose={() => setViewing(undefined)} onSaved={() => {
      documents.refresh()
      refreshKnowledge()
    }} />}
  </section>
}

function ChunkDrawer({ document, onClose, onSaved }: { document: KnowledgeDocument; onClose: () => void; onSaved: () => void }) {
  const [kind, setKind] = useState<'all' | 'parent' | 'child'>('all')
  const [editing, setEditing] = useState<Chunk>()
  const chunks = useApi<Chunk[]>(`/documents/${encodeURIComponent(document.id)}/chunks?chunk_type=all`)
  const action = useAction()

  function saveChunk(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!editing) return
    const content = String(new FormData(event.currentTarget).get('content'))
    void action.run(async () => {
      await api(`/chunks/${encodeURIComponent(editing.id)}`, { method: 'PUT', body: { content } })
      setEditing(undefined)
      chunks.refresh()
      onSaved()
    })
  }

  function renderChunk(chunk: Chunk, child = false) {
    return <article className={`chunk-card ${child ? 'chunk-child' : ''}`} key={chunk.id}>
      <div className="chunk-card-heading">
        <span className="kind-pill">{chunk.chunk_type === 'parent' ? '父分片' : '子分片'} {chunk.chunk_index + 1}</span>
        <Button variant="plain" icon={Pencil} onClick={() => { action.clearError(); setEditing(chunk) }}>编辑</Button>
      </div>
      <div className="chunk-metadata">{chunk.heading_path || '未记录章节'}{chunk.page_num > 0 ? ` · 第 ${chunk.page_num} 页` : ''}</div>
      <p className="chunk-content">{chunk.content}</p>
    </article>
  }

  const parents = (chunks.data ?? []).filter(chunk => chunk.chunk_type === 'parent')
  const children = (chunks.data ?? []).filter(chunk => chunk.chunk_type === 'child')
  const childrenByParent = new Map<string, Chunk[]>()
  for (const child of children) {
    const group = childrenByParent.get(child.parent_chunk_id)
    if (group) group.push(child)
    else childrenByParent.set(child.parent_chunk_id, [child])
  }

  return <Sheet title={`查看分片 · ${document.filename}`} drawer onClose={action.busy ? undefined : onClose}>
    {editing ? <form className="stack" onSubmit={saveChunk}>
      <Field label="分片正文"><textarea name="content" rows={14} required defaultValue={editing.content} /></Field>
      <Notice error>{action.error}</Notice>
      <div className="actions end"><Button disabled={action.busy} onClick={() => setEditing(undefined)}>取消</Button>
        <Button variant="primary" type="submit" disabled={action.busy}>保存并重算向量</Button></div>
    </form> : <>
      <Segmented label="分片类型" value={kind} onChange={setKind} options={[[ 'all', '全部' ], [ 'parent', '父分片' ], [ 'child', '子分片' ]]} />
      <Notice error>{chunks.error}</Notice>
      {chunks.loading && <p className="muted" role="status">正在读取分片…</p>}
      <div className="chunk-list">
        {kind === 'all' && parents.map(parent => <div className="chunk-group" key={parent.id}>
          {renderChunk(parent)}{(childrenByParent.get(parent.id) ?? []).map(child => renderChunk(child, true))}
        </div>)}
        {kind === 'parent' && parents.map(parent => renderChunk(parent))}
        {(kind === 'child' || kind === 'all' && !parents.length) && children.map(child => renderChunk(child))}
      </div>
      {chunks.data?.length === 0 && <p className="muted">文档暂无分片。</p>}
    </>}
  </Sheet>
}
