import { useState } from 'react'
import type { Root, PhrasingContent } from 'mdast'
import ReactMarkdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import { SKIP, visit } from 'unist-util-visit'
import { BookOpen, Check, FileText, Folder, Link2, ListChecks, Network, Pencil, Plus, RotateCcw, ScanSearch, Trash2 } from 'lucide-react'
import { api, ApiError } from '../api/client'
import { useAction, useApi } from '../api/hooks'
import type { KnowledgeDocument, WikiGraph, WikiIssue, WikiLintResult, WikiPage, WikiPageDetail, WikiRevision } from '../api/types'
import { Button, ChoiceList, ConfirmSheet, Disclosure, Empty, Field, Icon, IconButton, Notice, Sheet } from './ui'

const kinds: Record<string, string> = { concept: '概念', entity: '实体', summary: '摘要', synthesis: '综合', comparison: '对比', index: '索引' }
const issueKinds: Record<string, string> = { todo: '待修订', broken_link: '断链', contradiction: '矛盾', outdated: '内容过期', missing_source: '缺少来源' }
const views = [['page', BookOpen, '页面编辑'], ['graph', Network, '知识图谱'], ['issues', ListChecks, '协同问题单']] as const
type View = typeof views[number][0]
type Navigate = (slug: string) => void
const conflict = '页面已被他人更新，请刷新最新内容后合并保存'

function options(items: Record<string, string>) {
  return Object.entries(items).map(([key, label]) => <option value={key} key={key}>{label}</option>)
}

// 仅转换 Markdown 文本节点，代码示例和原有链接保持原样。
function remarkWikiLinks() {
  return (tree: Root) => {
    visit(tree, (node, index, parent) => {
      if (node.type === 'link' || node.type === 'linkReference') return SKIP
      if (node.type !== 'text' || index === undefined || !parent) return
      const parts: PhrasingContent[] = []
      let end = 0
      for (const match of node.value.matchAll(/\[\[([^\[\]|\r\n]+)(?:\|([^\[\]\r\n]+))?\]\]/g)) {
        const slug = match[1].trim().toLowerCase()
        if (match.index > end) parts.push({ type: 'text', value: node.value.slice(end, match.index) })
        parts.push({ type: 'link', url: '#wiki-' + encodeURIComponent(slug), children: [{ type: 'text', value: match[2] || slug }] })
        end = match.index + match[0].length
      }
      if (!parts.length) return
      if (end < node.value.length) parts.push({ type: 'text', value: node.value.slice(end) })
      parent.children.splice(index, 1, ...parts)
      return index + parts.length
    })
  }
}

function Reader({ page, open }: { page: WikiPage; open: Navigate }) {
  return <div className="markdown-body wiki-reader">
    {page.summary && <blockquote>{page.summary}</blockquote>}
    <ReactMarkdown remarkPlugins={[remarkGfm, remarkWikiLinks]} components={{
      a: ({ href, children }) => href?.startsWith('#wiki-')
        ? <button className="wiki-link" onClick={() => open(decodeURIComponent(href.slice(6)))}><Icon icon={Link2} size={13} />{children}</button>
        : <a href={href} target="_blank" rel="noreferrer">{children}</a>,
    }}>{page.content || '暂无正文'}</ReactMarkdown>
  </div>
}

function PageEditor({ page, documents, path, saved, cancel }: {
  page?: WikiPage; documents: KnowledgeDocument[]; path: string; saved: Navigate; cancel: () => void
}) {
  const action = useAction()
  const [latest, setLatest] = useState<WikiPage>()
  const [sources, setSources] = useState(page?.source_doc_ids ?? [])
  return <form className="extension-list" onSubmit={event => {
    event.preventDefault()
    const fields = Object.fromEntries(new FormData(event.currentTarget))
    void action.run(async () => {
      try {
        const result = await api<WikiPage>(path, { method: page ? 'PUT' : 'POST', body: {
          ...fields, source_doc_ids: sources, expected_version: latest?.version ?? page?.version ?? 0,
        } })
        saved(result.slug)
      } catch (error) {
        if (error instanceof ApiError && error.status === 409) throw new Error(page ? conflict : '页面标识已存在，请使用其他标识。')
        throw error
      }
    })
  }}>
    <h2>{page ? '编辑页面 · v' + (latest?.version ?? page.version) : '新建页面'}</h2>
    <Field label="标题"><input required name="title" defaultValue={page?.title} /></Field>
    {!page && <Field label="页面标识（slug）"><input required name="slug" placeholder="例如 product-guide" /></Field>}
    <Field label="目录路径"><input name="folder_path" defaultValue={page?.folder_path} placeholder="例如 产品/使用指南" /></Field>
    <div className="wiki-pair">
      <Field label="页面类型"><select name="page_type" defaultValue={page?.page_type}>{options(kinds)}</select></Field>
      <Field label="发布状态"><select name="status" defaultValue={page?.status}><option value="published">已发布</option><option value="draft">草稿</option></select></Field>
    </div>
    <Field label="摘要"><textarea rows={2} name="summary" defaultValue={page?.summary} /></Field>
    <Field label="正文 · Markdown"><textarea name="content" rows={13} defaultValue={page?.content} placeholder="使用 [[slug]] 或 [[slug|标题]] 关联其他页面" /></Field>
    {!!documents.length && <Disclosure title={'来源文档 · ' + sources.length}><ChoiceList label="关联文档" options={documents.map(doc => ({ id: doc.id, name: doc.filename }))} value={sources} onChange={setSources} /></Disclosure>}
    <Field label="变更说明"><input name="change_summary" placeholder="简要说明本次修改" /></Field>
    <Notice error>{action.error}</Notice>
    {action.error === conflict && <Button disabled={action.busy} onClick={() => void action.run(async () => {
      setLatest((await api<WikiPageDetail>(path)).page)
    })}>刷新最新内容并保留当前编辑</Button>}
    {latest && <Disclosure open title={'请合并以下最新内容 · v' + latest.version}>
      <strong>{latest.title}</strong><p>{latest.folder_path} · {kinds[latest.page_type]} · {latest.status === 'draft' ? '草稿' : '已发布'}</p>
      <p>{latest.summary}</p><pre className="json">{latest.content}</pre>
    </Disclosure>}
    <div className="actions end"><Button disabled={action.busy} onClick={cancel}>取消</Button><Button type="submit" disabled={action.busy || action.error === conflict} variant="primary" icon={Check}>保存页面</Button></div>
  </form>
}

function GraphView({ path, open }: { path: string; open: Navigate }) {
  const graph = useApi<WikiGraph>(path)
  if (graph.error) return <Notice error>无法读取知识图谱：{graph.error}</Notice>
  if (graph.loading) return <small>正在读取知识图谱…</small>
  if (!graph.data?.nodes.length) return <Empty icon={Network} title="暂无图谱节点">新建 Wiki 页面并在正文中添加双向链接。</Empty>
  const { nodes, edges } = graph.data
  const missing = [...new Set(edges.filter(edge => edge.broken).map(edge => edge.target_slug))]
  const items = [...nodes, ...missing.map(slug => ({ slug, title: slug, page_type: 'missing' }))]
  const radius = Math.max(145, items.length * 24)
  const width = radius * 2 + 180
  const height = radius * 2 + 96
  const positions = new Map(items.map((item, i) => {
    const angle = i * Math.PI * 2 / items.length - Math.PI / 2
    return [item.slug, { x: width / 2 + (items.length === 1 ? 0 : radius * Math.cos(angle)), y: height / 2 + (items.length === 1 ? 0 : radius * Math.sin(angle)) }]
  }))
  return <section className="extension-list">
    <div className="extension-heading"><h2>知识图谱</h2><small>{nodes.length} 个页面 · {edges.length} 条链接</small></div>
    <div className="wiki-legend">{Object.entries({ ...kinds, missing: '断链' }).map(([key, label]) => <span key={key} data-kind={key}>{label}</span>)}</div>
    <div className="wiki-canvas"><svg width={width} height={height} aria-label="页面链接关系">
      {edges.map(edge => {
        const a = positions.get(edge.source_slug)!, b = positions.get(edge.target_slug)!
        return <line key={edge.source_slug + ':' + edge.target_slug} x1={a.x} y1={a.y} x2={b.x} y2={b.y} strokeWidth={1.6}
          stroke={edge.broken ? 'var(--danger-text)' : 'var(--chart-vector)'} strokeDasharray={edge.broken ? '5 4' : undefined} />
      })}
      {items.map(item => {
        const { x, y } = positions.get(item.slug)!
        const broken = item.page_type === 'missing'
        return <g key={item.slug} data-kind={item.page_type} transform={'translate(' + x + ' ' + y + ')'}
          role={broken ? 'img' : 'button'} aria-label={item.title} tabIndex={broken ? undefined : 0}
          onClick={() => !broken && open(item.slug)} onKeyDown={event => {
            if (!broken && (event.key === 'Enter' || event.key === ' ')) { event.preventDefault(); open(item.slug) }
          }}>
          <title>{item.title}</title><rect x={-66} y={-18} width={132} height={36} rx={18} fill="var(--bg-page)" stroke="var(--node)" strokeDasharray={broken ? '4 3' : undefined} />
          <circle cx={-52} cy={0} r={4} fill="var(--node)" />
          <text textAnchor="middle" x={6} y={4} fill="var(--text-primary)">{item.title.length > 8 ? item.title.slice(0, 7) + '…' : item.title}</text>
        </g>
      })}
    </svg></div>
  </section>
}

function Issues({ path, open, slug }: { path: string; open: Navigate; slug: string }) {
  const issues = useApi<WikiIssue[]>(path)
  const action = useAction()
  const [creating, setCreating] = useState(false)
  const [resolving, setResolving] = useState<WikiIssue>()
  function close() { setCreating(false); setResolving(undefined); action.clearError() }
  return <section className="extension-list">
    <div className="extension-heading"><h2>协同问题单</h2><Button icon={Plus} onClick={() => setCreating(true)}>新建问题单</Button></div>
    <Notice error>{issues.error}</Notice>
    {issues.loading && <small>正在读取问题单…</small>}
    {!issues.error && !issues.loading && !issues.data?.length && <Empty icon={ListChecks} title="暂无协同问题" />}
    {issues.data?.map(issue => <article className="extension-card" key={issue.id}>
      <div className="extension-heading"><strong>{issue.title}</strong><span className={'extension-tag ' + (issue.status === 'open' ? 'active' : '')}>{issue.status === 'open' ? '待处理' : '已解决'}</span></div>
      <small>{issueKinds[issue.issue_type]} · {issue.severity === 'high' ? '高' : issue.severity === 'medium' ? '中' : '低'}优先级 · {new Date(issue.created_at).toLocaleString()}</small>
      {issue.description && <p>{issue.description}</p>}
      {issue.resolution_note && <p>处理结论：{issue.resolution_note}</p>}
      <div className="extension-heading">
        {issue.page_slug && <button className="wiki-link" onClick={() => open(issue.page_slug)}>{issue.page_slug}</button>}
        {issue.status === 'open' && <Button icon={Check} onClick={() => setResolving(issue)}>解决问题</Button>}
      </div>
    </article>)}
    {(creating || resolving) && <Sheet title={creating ? '新建问题单' : '解决问题'} onClose={action.busy ? undefined : close}>
      <form className="extension-list" onSubmit={event => {
        event.preventDefault()
        const fields = Object.fromEntries(new FormData(event.currentTarget))
        void action.run(async () => {
          if (resolving) await api(path + '/' + encodeURIComponent(resolving.id), { method: 'PUT', body: { ...fields, status: 'resolved' } })
          else await api(path, { method: 'POST', body: fields })
          issues.refresh(); close()
        })
      }}>
        {creating && <>
          <Field label="问题标题"><input required name="title" /></Field>
          <Field label="关联页面标识（选填）"><input name="page_slug" defaultValue={slug} /></Field>
          <div className="wiki-pair"><Field label="问题类型"><select name="issue_type">{options(issueKinds)}</select></Field>
            <Field label="优先级"><select name="severity" defaultValue="medium">{options({ low: '低', medium: '中', high: '高' })}</select></Field></div>
          <Field label="问题描述"><textarea rows={4} name="description" /></Field>
        </>}
        {resolving && <><strong>{resolving.title}</strong><Field label="处理结论"><textarea rows={4} required name="resolution_note" /></Field></>}
        <Notice error>{action.error}</Notice>
        <div className="actions end"><Button variant="primary" disabled={action.busy} type="submit">{creating ? '创建问题单' : '确认解决'}</Button></div>
      </form>
    </Sheet>}
  </section>
}

function Metadata({ detail, path, open, refresh, editing }: {
  detail: WikiPageDetail; path: string; open: Navigate; refresh: () => void; editing: boolean
}) {
  const revisions = useApi<WikiRevision[]>(path + '/revisions')
  const action = useAction()
  const { page, backlinks, source_docs } = detail
  return <aside className="wiki-meta extension-list">
    <div className="extension-heading"><strong>页面信息</strong><span className="extension-tag">v{page.version}</span></div>
    <small>{page.slug}<br />更新于 {new Date(page.updated_at).toLocaleString()}</small>
    <h3>反向链接 · {backlinks?.length ?? 0}</h3>
    {backlinks?.map(link => <button key={link.id} className="wiki-row" onClick={() => open(link.slug)}><Icon icon={Link2} size={15} />{link.title}</button>)}
    {!backlinks?.length && <small>暂无页面引用</small>}
    <h3>来源文档 · {source_docs?.length ?? 0}</h3>
    {source_docs?.map(doc => <div key={doc.id} className="wiki-row"><Icon icon={FileText} size={15} />{doc.filename}</div>)}
    {!source_docs?.length && <small>暂无关联文档</small>}
    <h3>版本历史</h3>
    <Notice error>{revisions.error || action.error}</Notice>
    {revisions.loading && <small>正在读取版本…</small>}
    <div className="extension-timeline">{revisions.data?.map(version => <article key={version.id}>
      <strong>v{version.version} · {version.editor_name}</strong>
      <small>{new Date(version.created_at).toLocaleString()}</small>
      <p>{version.change_summary || version.title}</p>
      <Disclosure title="查看快照"><pre className="json">{version.content}</pre></Disclosure>
      {version.version !== page.version && <Button icon={RotateCcw} variant="plain" disabled={editing || action.busy} onClick={() => void action.run(async () => {
        try {
          await api(path + '/rollback', { method: 'POST', body: { version: version.version, expected_version: page.version } })
          revisions.refresh(); refresh()
        } catch (error) {
          if (error instanceof ApiError && error.status === 409) throw new Error(conflict)
          throw error
        }
      })}>回滚到此版本</Button>}
    </article>)}</div>
  </aside>
}

export function WikiWorkspace({ kbId, documents }: { kbId: string; documents: KnowledgeDocument[] }) {
  const base = '/kbs/' + encodeURIComponent(kbId) + '/wiki'
  const [view, setView] = useState<View>('page')
  const [query, setQuery] = useState('')
  const [kind, setKind] = useState('')
  const [number, setNumber] = useState(1)
  const [selected, setSelected] = useState<string>()
  const [mode, setMode] = useState<'read' | 'edit' | 'new'>('read')
  const [deleting, setDeleting] = useState(false)
  const [inspection, setInspection] = useState(0)
  const [lint, setLint] = useState<WikiLintResult>()
  const action = useAction()
  const filter = new URLSearchParams({ query, page_type: kind, page: String(number), page_size: '50' })
  const pages = useApi<WikiPage[]>(base + '/pages?' + filter)
  const groups = new Map<string, WikiPage[]>()
  for (const page of pages.data ?? []) {
    const folder = page.folder_path || '根目录'
    if (!groups.has(folder)) groups.set(folder, [])
    groups.get(folder)!.push(page)
  }
  const slug = selected ?? pages.data?.[0]?.slug ?? ''
  const path = base + '/pages/' + encodeURIComponent(slug)
  const detail = useApi<WikiPageDetail>(view === 'page' && mode !== 'new' && slug ? path : null)
  const page = detail.data?.page
  function open(target: string) {
    setSelected(target); setView('page'); setMode('read')
  }
  function refresh() { pages.refresh(); detail.refresh() }
  return <div className="wiki-workspace card">
    <aside className="wiki-sidebar extension-list">
      <Button variant="primary" icon={Plus} onClick={() => { setView('page'); setMode('new') }}>新建页面</Button>
      <Button icon={ScanSearch} disabled={action.busy} onClick={() => void action.run(async () => {
        const result = await api<WikiLintResult>(base + '/lint', { method: 'POST' })
        setInspection(value => value + 1); setLint(result); setView('issues'); setMode('read')
      })}>{action.busy ? '巡检中…' : '断链巡检'}</Button>
      <Notice error>{action.error}</Notice>
      <nav aria-label="Wiki 视图">{views.map(([key, icon, label]) => <button key={key} className="wiki-row" aria-pressed={view === key}
        onClick={() => { if (view !== key) { setView(key); setMode('read') } }}><Icon icon={icon} size={16} />{label}</button>)}</nav>
      <label className="field-label"><input type="search" aria-label="搜索页面" placeholder="搜索标题或正文" value={query} onChange={event => { setQuery(event.target.value); setNumber(1) }} /></label>
      <label className="field-label"><select aria-label="筛选页面类型" value={kind} onChange={event => { setKind(event.target.value); setNumber(1) }}><option value="">全部类型</option>{options(kinds)}</select></label>
      <Notice error>{pages.error && '无法读取 Wiki 页面：' + pages.error}</Notice>
      {pages.loading && <small>正在读取目录…</small>}
      {!groups.size && !pages.loading && !pages.error && <small>{query || kind ? '没有匹配页面' : '目录暂无页面'}</small>}
      <div className="wiki-folders">{[...groups].map(([folder, items]) => <details open key={folder}>
        <summary><Icon icon={Folder} size={14} />{folder}</summary>
        {items.map(item => <button className="wiki-row" key={item.id} aria-current={view === 'page' && mode !== 'new' && slug === item.slug}
          onClick={() => open(item.slug)}><Icon icon={FileText} size={14} />{item.title}</button>)}
      </details>)}</div>
      {(number > 1 || pages.data?.length === 50) && <div className="extension-heading">
        <Button disabled={number === 1} onClick={() => setNumber(number - 1)}>上一页</Button>
        <Button disabled={pages.data?.length !== 50} onClick={() => setNumber(number + 1)}>下一页</Button>
      </div>}
    </aside>
    <section className="wiki-main">
      {view === 'graph' && <GraphView path={base + '/graph'} open={open} />}
      {view === 'issues' && <>
        {lint && <Notice>已巡检 {lint.scanned} 个页面，发现 {lint.counts.broken_link} 处断链。</Notice>}
        <Issues key={inspection} path={base + '/issues'} open={open} slug={slug} />
      </>}
      {view === 'page' && <>
        <Notice error>{detail.error && '无法读取页面「' + slug + '」：' + detail.error}</Notice>
        {detail.loading && <small>正在读取页面…</small>}
        {mode === 'read' && !slug && !pages.loading && <Empty icon={BookOpen} title="选择或新建 Wiki 页面">使用双向链接关联知识，协作维护页面版本。</Empty>}
        {mode === 'read' && page && <>
          <div className="extension-heading"><small>{kinds[page.page_type]} · {page.status === 'draft' ? '草稿' : '已发布'}</small>
            <div className="actions"><Button icon={Pencil} onClick={() => { setSelected(page.slug); setMode('edit') }}>编辑页面</Button>
              <IconButton label="删除页面" icon={Trash2} onClick={() => setDeleting(true)} /></div>
          </div>
          <h2 className="wiki-title">{page.title}</h2><Reader page={page} open={open} />
          {deleting && <ConfirmSheet title="删除页面" onClose={() => setDeleting(false)} onConfirm={async () => {
            await api(path, { method: 'DELETE' }); setSelected(undefined); setDeleting(false); pages.refresh()
          }}>确认删除「{page.title}」及其版本历史？</ConfirmSheet>}
        </>}
        {(mode === 'new' || (mode === 'edit' && page)) && <PageEditor key={mode === 'new' ? 'new' : page?.id} page={page} documents={documents}
          path={mode === 'new' ? base + '/pages' : path} cancel={() => setMode('read')} saved={target => {
            open(target); setQuery(''); setKind(''); setNumber(1); refresh()
          }} />}
      </>}
    </section>
    {detail.data && <Metadata key={detail.data.page.id + ':' + detail.data.page.version} detail={detail.data} path={path} open={open} refresh={refresh} editing={mode === 'edit'} />}
  </div>
}
