import { useState } from 'react'
import type { FormEvent } from 'react'
import { Search } from 'lucide-react'
import { api } from '../api/client'
import { useAction } from '../api/hooks'
import type { KnowledgeBase, KnowledgeDocument, KnowledgeSearchResult } from '../api/types'
import { Button, Disclosure, Empty, Field, Notice, Toggle } from './ui'

function score(value: number | undefined) {
  return value === undefined ? '—' : value.toFixed(4)
}

export function RetrievalTest({ knowledge, documents }: { knowledge: KnowledgeBase; documents: KnowledgeDocument[] }) {
  const [rerank, setRerank] = useState(knowledge.rerank_enabled)
  const [result, setResult] = useState<KnowledgeSearchResult>()
  const action = useAction()

  function search(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const data = new FormData(event.currentTarget)
    const query = String(data.get('query')).trim()
    if (!query) return
    setResult(undefined)
    void action.run(async () => {
      setResult(await api<KnowledgeSearchResult>(`/kbs/${encodeURIComponent(knowledge.id)}/search`, {
        method: 'POST',
        body: { query, mode: data.get('mode'), top_k: Number(data.get('top_k')), rerank },
      }))
    })
  }

  const trace = result?.trace
  const vectors = new Map(trace?.vector_hits.map(hit => [hit.chunk_id, hit.score]))
  const keywords = new Map(trace?.keyword_hits.map(hit => [hit.chunk_id, hit.score]))
  const reranked = new Map(trace?.rerank_changes.map(hit => [hit.chunk_id, hit]))
  const rows = [...(trace?.rrf_hits ?? [])].sort((a, b) => (reranked.get(a.chunk_id)?.rank ?? a.rank) - (reranked.get(b.chunk_id)?.rank ?? b.rank))
  const docNames = new Map(documents.map(document => [document.id, document.filename]))

  return <section className="retrieval-panel">
    <form className="retrieval-form card" onSubmit={search}>
      <Field label="查询词"><input name="query" required placeholder="输入要检索的问题或关键词" /></Field>
      <div className="retrieval-fields">
        <Field label="检索模式"><select name="mode" defaultValue="hybrid">
          <option value="hybrid">混合检索</option><option value="semantic">纯语义检索</option><option value="keyword">全文关键词检索</option>
        </select></Field>
        <Field label="返回条数"><input type="number" name="top_k" min={1} max={100} required defaultValue={Math.min(100, knowledge.rerank_top_k)} /></Field>
        <Toggle label="启用 Rerank" checked={rerank} onChange={setRerank} />
        <Button variant="primary" icon={Search} type="submit" disabled={action.busy}>{action.busy ? '正在检索…' : '开始检索'}</Button>
      </div>
    </form>
    <Notice error>{action.error}</Notice>
    {result && <div className="retrieval-results">
      <div className="section-heading"><div><h2>召回上下文</h2><p>共 {result.contexts.length} 段</p></div></div>
      {result.contexts.length === 0 && <Empty icon={Search} title="未找到符合条件的上下文" />}
      {result.contexts.map(context => <article className="retrieval-context card" key={context.index}>
        <div className="retrieval-context-heading"><div><h3>{context.doc_name}</h3><p>{[context.heading_path, context.page_num ? `第 ${context.page_num} 页` : ''].filter(Boolean).join(' · ')}</p></div>
          <span className="kind-pill">相关度 {(context.score * 100).toFixed(1)}%</span></div>
        <p className="retrieval-excerpt">{context.content}</p>
      </article>)}
      {rows.length > 0 && <section className="retrieval-scores card">
        <h2>候选分片得分</h2>
        <div className="table-scroll" tabIndex={0} role="region" aria-label="候选分片得分">
          <table className="data-table">
            <thead><tr><th>文档与分片</th><th>向量分</th><th>关键词分</th><th>RRF 融合分</th><th>Rerank 分数</th><th>重排名次</th></tr></thead>
            <tbody>{rows.map(hit => {
              const rerankHit = reranked.get(hit.chunk_id)
              return <tr key={hit.chunk_id}>
                <td>{docNames.get(hit.doc_id) ?? hit.doc_id}<small title={hit.chunk_id}>{hit.chunk_id}</small></td>
                <td>{score(vectors.get(hit.chunk_id))}</td><td>{score(keywords.get(hit.chunk_id))}</td><td>{score(hit.score)}</td>
                <td>{score(rerankHit?.score)}</td><td>{rerankHit ? `${rerankHit.previous_rank} → ${rerankHit.rank}` : hit.rank}</td>
              </tr>
            })}</tbody>
          </table>
        </div>
        <Disclosure title="如何阅读检索结果"><p>正文按父分片合并展示。候选分数按参与检索与重排的分片展示。</p></Disclosure>
      </section>}
    </div>}
  </section>
}
