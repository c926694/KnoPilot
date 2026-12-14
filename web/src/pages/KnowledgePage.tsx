import { useEffect, useMemo, useRef, useState } from 'react'
import type { DragEvent, FormEvent } from 'react'
import { AlertCircle, Check, ChevronRight, CircleDashed, FileText, FolderKanban, LoaderCircle, Pencil, Plus, RotateCcw, Trash2, UploadCloud } from 'lucide-react'
import { api } from '../api/client'
import { useAction, useApi } from '../api/hooks'
import type { Chunk, DocumentStatus, KnowledgeBase, KnowledgeConfig, KnowledgeDocument } from '../api/types'
import { Button, ConfirmSheet, Empty, Field, Icon, IconButton, Notice, PageHeading, Segmented, Sheet, Toggle } from '../components/ui'

const emptyConfig: KnowledgeConfig = {
  name: '', description: '', visibility: 'tenant', parent_chunk_size: 1200, chunk_size: 400,
  chunk_overlap: 80, embedding_model: 'local-hash-384', vector_weight: 0.65, keyword_weight: 0.35,
  rerank_enabled: true, rerank_top_k: 6, score_threshold: 0.05,
}

const activeStatuses: DocumentStatus[] = ['pending', 'parsing', 'chunking', 'embedding']
const statusText: Record<DocumentStatus, string> = {
  pending: '等待处理', parsing: '正在解析', chunking: '正在分片', embedding: '正在生成向量', ready: '已就绪', failed: '处理失败',
}
const statusIcon: Record<DocumentStatus, typeof CircleDashed> = {
  pending: CircleDashed, parsing: LoaderCircle, chunking: LoaderCircle, embedding: LoaderCircle, ready: Check, failed: AlertCircle,
}

function bytes(value: number) {
  if (value < 1024) return `${value} B`
  if (value < 1024 * 1024) return `${(value / 1024).toFixed(1)} KB`
  return `${(value / 1024 / 1024).toFixed(1)} MB`
}

export function KnowledgePage() {
  const knowledge = useApi<KnowledgeBase[]>('/kbs')
  const [selectedId, setSelectedId] = useState('')
  const selected = knowledge.data?.find(item => item.id === selectedId)
  const documentPath = selectedId ? `/kbs/${encodeURIComponent(selectedId)}/documents` : null
  const documents = useApi<KnowledgeDocument[]>(documentPath)
  const [editing, setEditing] = useState<KnowledgeBase | null | undefined>()
  const [rerankEnabled, setRerankEnabled] = useState(emptyConfig.rerank_enabled)
  const [deleteTarget, setDeleteTarget] = useState<{ type: 'kb' | 'doc'; id: string; name: string }>()
  const [chunkDocument, setChunkDocument] = useState<KnowledgeDocument>()
  const [chunkType, setChunkType] = useState<'all' | 'parent' | 'child'>('all')
  const [editingChunk, setEditingChunk] = useState<Chunk>()
  const [uploading, setUploading] = useState(false)
  const [overwrite, setOverwrite] = useState(false)
  const fileInput = useRef<HTMLInputElement>(null)
  const action = useAction()
  const chunkPath = chunkDocument ? `/documents/${encodeURIComponent(chunkDocument.id)}/chunks?chunk_type=${chunkType}` : null
  const chunks = useApi<Chunk[]>(chunkPath)

  const counts = useMemo(() => ({
    docs: knowledge.data?.reduce((sum, item) => sum + (item.document_count ?? 0), 0) ?? 0,
    chunks: knowledge.data?.reduce((sum, item) => sum + (item.chunk_count ?? 0), 0) ?? 0,
  }), [knowledge.data])

  async function uploadFiles(files: FileList | File[]) {
    if (!selectedId || files.length === 0) return
    setUploading(true)
    action.clearError()
    try {
      await action.run(async () => {
      for (const file of Array.from(files)) {
        const body = new FormData()
        body.append('file', file)
        const query = overwrite ? '?overwrite=true' : ''
        await api(`/kbs/${encodeURIComponent(selectedId)}/documents/upload${query}`, { method: 'POST', body })
      }
      documents.refresh()
      knowledge.refresh()
      })
    } finally {
      setUploading(false)
    }
  }

  function onDrop(event: DragEvent<HTMLDivElement>) {
    event.preventDefault()
    void uploadFiles(event.dataTransfer.files)
  }

  async function saveConfig(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (editing === undefined) return
    const form = new FormData(event.currentTarget)
    const config: KnowledgeConfig = {
      name: String(form.get('name')).trim(),
      description: String(form.get('description')),
      visibility: String(form.get('visibility')) as KnowledgeConfig['visibility'],
      parent_chunk_size: Number(form.get('parent_chunk_size')),
      chunk_size: Number(form.get('chunk_size')),
      chunk_overlap: Number(form.get('chunk_overlap')),
      embedding_model: String(form.get('embedding_model')),
      vector_weight: Number(form.get('vector_weight')),
      keyword_weight: Number(form.get('keyword_weight')),
      rerank_enabled: rerankEnabled,
      rerank_top_k: Number(form.get('rerank_top_k')),
      score_threshold: Number(form.get('score_threshold')),
    }
    await action.run(async () => {
      if (editing) await api(`/kbs/${encodeURIComponent(editing.id)}`, { method: 'PUT', body: config })
      else await api('/kbs', { method: 'POST', body: config })
      setEditing(undefined)
      knowledge.refresh()
    })
  }

  async function deleteItem() {
    if (!deleteTarget) return
    await api(deleteTarget.type === 'kb'
      ? `/kbs/${encodeURIComponent(deleteTarget.id)}`
      : `/documents/${encodeURIComponent(deleteTarget.id)}`, { method: 'DELETE' })
    setDeleteTarget(undefined)
    if (deleteTarget.type === 'kb') {
      setSelectedId(current => current === deleteTarget.id ? '' : current)
      knowledge.refresh()
    } else {
      documents.refresh()
      knowledge.refresh()
    }
  }

  async function retryDocument(document: KnowledgeDocument) {
    await action.run(async () => {
      await api(`/documents/${encodeURIComponent(document.id)}/retry`, { method: 'POST' })
      documents.refresh()
    })
  }

  async function saveChunk(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!editingChunk) return
    const form = new FormData(event.currentTarget)
    const content = String(form.get('content'))
    await action.run(async () => {
      await api(`/chunks/${encodeURIComponent(editingChunk.id)}`, { method: 'PUT', body: { content } })
      setEditingChunk(undefined)
      chunks.refresh()
    })
  }

  const active = (documents.data ?? []).some(item => activeStatuses.includes(item.status))

  useEffect(() => {
    if (!active) return
    const timer = window.setInterval(() => documents.refresh(), 2000)
    return () => window.clearInterval(timer)
  }, [active, selectedId])

  return <section className="page-content">
    <PageHeading title="知识库" actions={<Button variant="primary" icon={Plus} onClick={() => { action.clearError(); setRerankEnabled(emptyConfig.rerank_enabled); setEditing(null) }}>新建知识库</Button>}>
      管理文档、分片和检索配置
    </PageHeading>
    <div className="overview-strip">
      <div className="overview-stat"><span>知识库</span><strong>{knowledge.data?.length ?? 0}</strong></div>
      <div className="overview-stat"><span>文档</span><strong>{counts.docs}</strong></div>
      <div className="overview-stat"><span>分片</span><strong>{counts.chunks}</strong></div>
    </div>
    <Notice error>{knowledge.error || action.error}</Notice>
    {knowledge.loading && <p className="muted">正在读取知识库…</p>}
    {!knowledge.loading && knowledge.data?.length === 0 && <Empty icon={FolderKanban} title="还没有知识库">
      创建知识库后即可上传资料并用于对话检索。
    </Empty>}
    <div className="knowledge-layout">
      <div className="knowledge-list">
        {(knowledge.data ?? []).map(item => <article className={`knowledge-card card ${selectedId === item.id ? 'is-selected' : ''}`} key={item.id}>
          <button className="knowledge-card-main" type="button" onClick={() => { setSelectedId(item.id); action.clearError() }}>
            <span className="knowledge-card-icon"><Icon icon={FolderKanban} size={21} /></span>
            <span className="knowledge-card-copy"><strong>{item.name}</strong><span>{item.description || '暂无描述'}</span>
              <small>{item.visibility === 'tenant' ? '工作空间共享' : '仅自己可见'} · {item.document_count ?? 0} 份文档 · {item.chunk_count ?? 0} 个分片</small></span>
            <Icon icon={ChevronRight} className="muted" />
          </button>
          <div className="knowledge-card-actions">
            <IconButton label="编辑知识库" icon={Pencil} onClick={() => { action.clearError(); setRerankEnabled(item.rerank_enabled); setEditing(item) }} />
            <IconButton label="删除知识库" icon={Trash2} onClick={() => setDeleteTarget({ type: 'kb', id: item.id, name: item.name })} />
          </div>
        </article>)}
      </div>
      <section className="document-panel">
        {!selected && <Empty icon={FileText} title="选择一个知识库">选择后可以上传文档和查看处理状态。</Empty>}
        {selected && <>
          <div className="section-heading"><div><h2>{selected.name}</h2><p>{selected.description || '文档与分片'}</p></div>
            <Button variant="secondary" icon={UploadCloud} disabled={uploading} onClick={() => fileInput.current?.click()}>
              {uploading ? '正在上传…' : '上传文档'}
            </Button>
            <input ref={fileInput} className="visually-hidden" type="file" multiple accept=".md,.markdown,.html,.htm,.txt,.csv,.xlsx,.xls,.docx,.pdf"
              onChange={event => { if (event.target.files) void uploadFiles(event.target.files); event.target.value = '' }} />
          </div>
          <label className="toggle overwrite-toggle"><input type="checkbox" checked={overwrite} onChange={event => setOverwrite(event.target.checked)} />
            <span className="toggle-track" aria-hidden="true" /><span>覆盖同名或同哈希文档</span></label>
          <div className="upload-dropzone" onDragOver={event => event.preventDefault()} onDrop={onDrop} onClick={() => fileInput.current?.click()} role="button" tabIndex={0}
            onKeyDown={event => { if (event.key === 'Enter' || event.key === ' ') fileInput.current?.click() }}>
            <Icon icon={UploadCloud} size={26} /><strong>拖放文件到这里，或点击选择</strong>
            <span>支持 Markdown、HTML、TXT、CSV、Excel、DOCX 和 PDF</span>
          </div>
          <Notice error>{documents.error || action.error}</Notice>
          <div className="document-list" aria-live="polite">
            {(documents.data ?? []).map(document => {
              const Glyph = statusIcon[document.status]
              return <article className="document-row" key={document.id}>
                <span className="document-icon"><Icon icon={FileText} /></span>
                <div className="document-main"><strong>{document.filename}</strong><small>{bytes(document.file_size)} · {document.parent_chunk_count + document.child_chunk_count} 个分片</small>
                  <span className={`status-badge status-${document.status}`}><Icon icon={Glyph} size={15} />{statusText[document.status]}</span>
                  {document.status === 'failed' && <p className="error-detail">{document.error_message || '文档处理失败'}</p>}
                </div>
                <div className="document-actions">
                  {document.status === 'ready' && <Button variant="plain" onClick={() => { setChunkDocument(document); setChunkType('all') }}>查看分片</Button>}
                  {document.status === 'failed' && <IconButton label="重试入库" icon={RotateCcw} onClick={() => void retryDocument(document)} />}
                  <IconButton label={`删除 ${document.filename}`} icon={Trash2} onClick={() => setDeleteTarget({ type: 'doc', id: document.id, name: document.filename })} />
                </div>
              </article>
            })}
            {!documents.loading && documents.data?.length === 0 && <p className="muted document-empty">上传第一份文档以开始检索。</p>}
            {documents.loading && <p className="muted document-empty">正在读取文档…</p>}
            {active && <p className="polling-note"><LoaderCircle size={14} />正在更新文档处理状态</p>}
          </div>
        </>}
      </section>
    </div>

    {editing !== undefined && <Sheet title={editing ? '配置知识库' : '新建知识库'} onClose={() => setEditing(undefined)}>
      <form className="stack form-grid" onSubmit={event => void saveConfig(event)}>
        <Field label="名称"><input name="name" required defaultValue={editing?.name ?? ''} /></Field>
        <Field label="描述"><textarea name="description" rows={2} defaultValue={editing?.description ?? ''} /></Field>
        <Field label="可见范围"><select name="visibility" defaultValue={editing?.visibility ?? emptyConfig.visibility}><option value="tenant">工作空间</option><option value="private">仅自己</option></select></Field>
        <div className="field-pair">
          <Field label="父分片大小"><input name="parent_chunk_size" type="number" min="1" required defaultValue={editing?.parent_chunk_size ?? emptyConfig.parent_chunk_size} /></Field>
          <Field label="子分片大小"><input name="chunk_size" type="number" min="1" required defaultValue={editing?.chunk_size ?? emptyConfig.chunk_size} /></Field>
        </div>
        <div className="field-pair">
          <Field label="重叠长度"><input name="chunk_overlap" type="number" min="0" required defaultValue={editing?.chunk_overlap ?? emptyConfig.chunk_overlap} /></Field>
          <Field label="Embedding 模型"><input name="embedding_model" defaultValue={editing?.embedding_model ?? ''} placeholder="使用租户默认模型" /></Field>
        </div>
        <div className="field-pair">
          <Field label="向量权重"><input name="vector_weight" type="number" min="0" max="1" step="0.05" defaultValue={editing?.vector_weight ?? emptyConfig.vector_weight} /></Field>
          <Field label="关键词权重"><input name="keyword_weight" type="number" min="0" max="1" step="0.05" defaultValue={editing?.keyword_weight ?? emptyConfig.keyword_weight} /></Field>
        </div>
        <Toggle label="启用 Rerank" checked={rerankEnabled} onChange={setRerankEnabled} />
        <div className="field-pair">
          <Field label="Rerank Top-K"><input name="rerank_top_k" type="number" min="1" defaultValue={editing?.rerank_top_k ?? emptyConfig.rerank_top_k} /></Field>
          <Field label="分数阈值"><input name="score_threshold" type="number" min="0" max="1" step="0.01" defaultValue={editing?.score_threshold ?? emptyConfig.score_threshold} /></Field>
        </div>
        <Notice error>{action.error}</Notice>
        <div className="actions end"><Button onClick={() => setEditing(undefined)}>取消</Button><Button variant="primary" type="submit" disabled={action.busy}>保存配置</Button></div>
      </form>
    </Sheet>}

    {chunkDocument && <Sheet title={`分片 · ${chunkDocument.filename}`} onClose={() => { setChunkDocument(undefined); setEditingChunk(undefined) }}>
      <div className="chunk-toolbar"><Segmented label="分片类型" value={chunkType} options={[[ 'all', '全部' ], [ 'parent', '父分片' ], [ 'child', '子分片' ]]}
        onChange={value => setChunkType(value)} /></div>
      <Notice error>{chunks.error || action.error}</Notice>
      <div className="chunk-list">
        {(chunks.data ?? []).map(chunk => <article className="chunk-card" key={chunk.id}>
          <div className="chunk-card-heading"><span className={`kind-pill kind-${chunk.chunk_type}`}>{chunk.chunk_type === 'parent' ? '父分片' : '子分片'} · {chunk.chunk_index + 1}</span>
            <Button variant="plain" icon={Pencil} onClick={() => { action.clearError(); setEditingChunk(chunk) }}>编辑</Button></div>
          <div className="chunk-metadata">{chunk.heading_path || '未记录章节'}{chunk.page_num ? ` · 第 ${chunk.page_num} 页` : ''} · 偏移 {chunk.start_offset}–{chunk.end_offset}</div>
          <p className="chunk-content">{chunk.content}</p>
        </article>)}
        {!chunks.loading && chunks.data?.length === 0 && <p className="muted">这个文档没有符合筛选条件的分片。</p>}
      </div>
    </Sheet>}

    {editingChunk && <Sheet title="编辑分片" onClose={() => setEditingChunk(undefined)}>
      <form className="stack" onSubmit={event => void saveChunk(event)}>
        <div className="chunk-metadata">{editingChunk.heading_path || '未记录章节'} · {editingChunk.chunk_type === 'parent' ? '父分片' : '子分片'}</div>
        <Field label="分片正文"><textarea name="content" rows={12} required defaultValue={editingChunk.content} /></Field>
        <Notice error>{action.error}</Notice>
        <div className="actions end"><Button onClick={() => setEditingChunk(undefined)}>取消</Button><Button variant="primary" type="submit" disabled={action.busy}>保存并重算向量</Button></div>
      </form>
    </Sheet>}

    {deleteTarget && <ConfirmSheet title={deleteTarget.type === 'kb' ? '删除知识库' : '删除文档'} onClose={() => setDeleteTarget(undefined)} onConfirm={deleteItem}>
      确认删除“{deleteTarget.name}”及其关联内容？
    </ConfirmSheet>}
  </section>
}
