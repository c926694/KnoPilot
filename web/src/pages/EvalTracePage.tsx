import { useMemo, useState } from 'react'
import type { FormEvent } from 'react'
import { Activity, BarChart3, ChevronDown, Clock3, Download, FileUp, GitBranch, Play, Plus, Search, X } from 'lucide-react'
import { api } from '../api/client'
import { useAction, useApi } from '../api/hooks'
import type { BenchmarkSeedResult, EvalCase, EvalDataset, EvalDatasetInput, EvalRun, Span, Trace, TraceDetail } from '../api/types'
import { Button, Disclosure, Empty, Field, Icon, Notice, PageHeading, Segmented, Sheet } from '../components/ui'
import { useWorkspaceResources } from '../context/WorkspaceResources'

const exampleCases: EvalCase[] = [
  { query: '请总结这份资料中的主要观点。', expected_answer: '填写期望回答或要点。', expected_doc_ids: [] },
]

function JsonValue({ value }: { value: unknown }) {
  return <pre className="json">{typeof value === 'string' ? value : JSON.stringify(value, null, 2)}</pre>
}

function MetricChart({ run }: { run: EvalRun }) {
  const values = [
    ['Recall@K', run.vector_metrics.recall_at_k, run.hybrid_metrics.recall_at_k],
    ['MRR', run.vector_metrics.mrr, run.hybrid_metrics.mrr],
    ['NDCG', run.vector_metrics.ndcg, run.hybrid_metrics.ndcg],
  ] as const
  const latencies = [
    ['纯向量检索', run.vector_metrics.avg_latency_ms, 'bar-vector'],
    ['混合检索 + Rerank', run.hybrid_metrics.avg_latency_ms, 'bar-hybrid'],
  ] as const
  const maxLatency = Math.max(1, ...latencies.map(([, value]) => value))
  return <div className="metric-chart">
    <div className="chart-legend"><span><i className="legend-vector" />纯向量检索</span><span><i className="legend-hybrid" />混合检索 + Rerank</span></div>
    <div className="chart-bars" role="img" aria-label={values.map(([name, vector, hybrid]) =>
      `${name} 纯向量检索 ${(vector * 100).toFixed(1)}%，混合检索 ${(hybrid * 100).toFixed(1)}%`).join('。')}>
      {values.map(([name, vector, hybrid]) => <div className="chart-group" key={name}>
        <div className="chart-column"><span className="bar-value">{(vector * 100).toFixed(1)}%</span><div className="bar bar-vector" style={{ height: `${Math.max(2, Math.min(vector * 100, 100))}%` }} /></div>
        <div className="chart-column"><span className="bar-value">{(hybrid * 100).toFixed(1)}%</span><div className="bar bar-hybrid" style={{ height: `${Math.max(2, Math.min(hybrid * 100, 100))}%` }} /></div>
        <strong>{name}</strong>
      </div>)}
    </div>
    <div className="latency-compare"><h3>平均耗时</h3>
      <dl>{latencies.map(([name, value, style]) => <div key={name}>
        <dt>{name}</dt><dd>
          <span className="latency-track" aria-hidden="true"><i className={style} style={{ width: `${value / maxLatency * 100}%` }} /></span>
          <strong>{value.toFixed(1)} ms</strong>
        </dd>
      </div>)}</dl>
    </div>
  </div>
}

function RetrievalTable({ span }: { span: Span }) {
  const data = (span.output_data && typeof span.output_data === 'object' ? span.output_data : span.input_data) as Record<string, unknown> | null
  const rows = Array.isArray(data) ? data : Array.isArray(data?.results) ? data.results : []
  if (rows.length === 0) return <div className="retrieval-detail"><JsonValue value={span.input_data} /><JsonValue value={span.output_data} /></div>
  return <div className="table-scroll"><table className="data-table"><thead><tr><th>分片</th><th>向量分数</th><th>全文分数</th><th>RRF 融合</th><th>重排名次</th></tr></thead>
    <tbody>{rows.map((item, index) => {
      const row = item as Record<string, unknown>
      return <tr key={String(row.chunk_id ?? index)}><td>{String(row.chunk_id ?? row.id ?? `结果 ${index + 1}`)}</td>
        <td>{formatNumber(row.vector_score)}</td><td>{formatNumber(row.keyword_score ?? row.full_text_score)}</td><td>{formatNumber(row.rrf_score)}</td>
        <td>{String(row.rank_before ?? '—')} → {String(row.rank_after ?? '—')}</td></tr>
    })}</tbody></table></div>
}

function formatNumber(value: unknown) {
  return typeof value === 'number' ? value.toFixed(4) : '—'
}

export function EvalTracePage() {
  const [mode, setMode] = useState<'evaluation' | 'traces'>('evaluation')
  const { knowledge } = useWorkspaceResources()
  const datasets = useApi<EvalDataset[]>('/eval/datasets')
  const [datasetId, setDatasetId] = useState('')
  const [runId, setRunId] = useState('')
  const [createDataset, setCreateDataset] = useState(false)
  const [traceQuery, setTraceQuery] = useState('')
  const [traceId, setTraceId] = useState('')
  const action = useAction()
  const seed = useAction()
  const runs = useApi<EvalRun[]>('/eval/runs')
  const runPath = runId ? `/eval/runs/${encodeURIComponent(runId)}` : null
  const selectedRun = useApi<EvalRun>(runPath)
  const traces = useApi<Trace[]>(`/traces${traceQuery ? `?session_id=${encodeURIComponent(traceQuery)}` : ''}`)
  const traceDetail = useApi<TraceDetail>(traceId ? `/traces/${encodeURIComponent(traceId)}` : null)
  const selectedDataset = useMemo(() => datasets.data?.find(item => item.id === datasetId), [datasetId, datasets.data])

  async function createDataSet(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const form = new FormData(event.currentTarget)
    await action.run(async () => {
      const cases = JSON.parse(String(form.get('cases'))) as EvalCase[]
      const body: EvalDatasetInput = {
        kb_id: String(form.get('kb_id')),
        name: String(form.get('name')).trim(),
        description: String(form.get('description')),
        cases,
      }
      const created = await api<EvalDataset>('/eval/datasets', { method: 'POST', body })
      setDatasetId(created.id)
      setCreateDataset(false)
      datasets.refresh()
    })
  }

  async function runEvaluation() {
    if (!datasetId) return
    await action.run(async () => {
      const result = await api<EvalRun>(`/eval/datasets/${encodeURIComponent(datasetId)}/run`, { method: 'POST' })
      setRunId(result.id)
      runs.refresh()
    })
  }

  const currentRun = selectedRun.data ?? runs.data?.find(item => item.id === runId)

  return <section className="page-content">
    <PageHeading title="评测与追踪" actions={<Segmented label="工作区" value={mode} options={[[ 'evaluation', 'RAG 离线评测' ], [ 'traces', 'Trace 回放' ]]}
      onChange={value => { setMode(value); action.clearError() }} />}>
      使用真实知识库数据检查检索质量与 Agent 执行过程
    </PageHeading>
    <Notice error>{action.error || (mode === 'evaluation' ? datasets.error || runs.error : traces.error || traceDetail.error)}</Notice>

    {mode === 'evaluation' && <div className="eval-layout">
      <section className="eval-controls card">
        <div className="section-heading"><div><h2>评测数据集</h2><p>为知识库准备查询和期望命中内容</p></div><Button variant="secondary" icon={Plus} onClick={() => { action.clearError(); setCreateDataset(true) }}>导入或新建</Button></div>
        <Button className="benchmark-import" icon={Download} disabled={action.busy || seed.busy} onClick={() => void seed.run(async () => {
          const result = await api<BenchmarkSeedResult>('/eval/datasets/seed-benchmark', { method: 'POST' })
          knowledge.refresh()
          datasets.refresh()
          setDatasetId(result.dataset.id)
          setRunId('')
        })}>{seed.busy ? '正在导入企业语料与评测集…' : '导入企业基准集'}</Button>
        <Notice error>{seed.error}</Notice>
        <label className="field-label"><span>选择数据集</span><select value={datasetId} onChange={event => setDatasetId(event.target.value)}>
          <option value="">选择评测数据集</option>{(datasets.data ?? []).map(dataset => <option key={dataset.id} value={dataset.id}>{dataset.name} · {dataset.cases.length} 条用例</option>)}
        </select></label>
        {selectedDataset && <div className="dataset-summary"><strong>{selectedDataset.name}</strong><p>{selectedDataset.description || '暂无说明'}</p><small>{selectedDataset.cases.length} 条测试用例</small></div>}
        <Button variant="primary" icon={Play} disabled={!datasetId || action.busy || seed.busy} onClick={() => void runEvaluation()}>运行批量评测</Button>
        <div className="run-history"><h3>历史运行</h3>{(runs.data ?? []).map(run => <button className="run-row" key={run.id} type="button" aria-pressed={run.id === runId}
          onClick={() => setRunId(run.id)}><span><strong>{new Date(run.created_at).toLocaleString()}</strong><small>{run.status === 'completed' ? '已完成' : run.status === 'running' ? '运行中' : '失败'}</small></span><Icon icon={ChevronDown} /></button>)}
          {runs.data?.length === 0 && <p className="muted">尚无评测记录</p>}</div>
      </section>
      <section className="eval-results">
        {!currentRun && <Empty icon={BarChart3} title="选择或运行一次评测">评测结果会显示两种检索方式的指标和逐条命中详情。</Empty>}
        {currentRun && <>
          <div className="metric-cards">
            <div className="metric-card card"><span>Recall@K</span><strong>{(currentRun.hybrid_metrics.recall_at_k * 100).toFixed(1)}%</strong><small>纯向量 {(currentRun.vector_metrics.recall_at_k * 100).toFixed(1)}%</small></div>
            <div className="metric-card card"><span>MRR</span><strong>{currentRun.hybrid_metrics.mrr.toFixed(3)}</strong><small>纯向量 {currentRun.vector_metrics.mrr.toFixed(3)}</small></div>
            <div className="metric-card card"><span>NDCG</span><strong>{currentRun.hybrid_metrics.ndcg.toFixed(3)}</strong><small>纯向量 {currentRun.vector_metrics.ndcg.toFixed(3)}</small></div>
          </div>
          <section className="chart-card card"><div className="section-heading"><div><h2>检索效果对比</h2><p>本次运行的实际评测结果</p></div><span className={`status-badge status-${currentRun.status}`}>{currentRun.status === 'completed' ? '已完成' : currentRun.status === 'running' ? '正在运行' : '运行失败'}</span></div>
            <MetricChart run={currentRun} /></section>
          <section className="case-results"><h2>逐条用例</h2>
            {(currentRun.case_results ?? []).map((result, index) => <details className="case-card card" key={result.case_id ?? `${result.query}-${index}`}>
              <summary><span>{result.query}</span><Icon icon={ChevronDown} /></summary>
              <div className="case-columns"><div><h3>纯向量检索</h3><JsonValue value={result.vector_only} /></div><div><h3>混合检索 + Rerank</h3><JsonValue value={result.hybrid_rerank} /></div></div>
            </details>)}
          </section>
        </>}
      </section>
    </div>}

    {mode === 'traces' && <div className="trace-layout">
      <aside className="trace-list-panel card">
        <label className="search-field"><Icon icon={Search} size={17} /><input aria-label="按会话 ID 搜索" value={traceQuery} onChange={event => setTraceQuery(event.target.value)} placeholder="按会话 ID 搜索" /><button aria-label="清空筛选" type="button" onClick={() => setTraceQuery('')}><Icon icon={X} size={16} /></button></label>
        <div className="trace-list">
          {(traces.data ?? []).map(trace => <button className="trace-row" key={trace.id} type="button" aria-pressed={traceId === trace.id} onClick={() => setTraceId(trace.id)}>
            <span className="trace-row-top"><strong>{trace.query || '未命名问题'}</strong><small>{trace.status}</small></span>
            <span className="trace-row-meta"><span>{trace.duration_ms} ms</span><span>{trace.total_tokens} tokens</span></span>
            <small>{new Date(trace.created_at).toLocaleString()}</small>
          </button>)}
          {!traces.loading && traces.data?.length === 0 && <p className="muted">没有匹配的 Trace</p>}
        </div>
      </aside>
      <section className="trace-detail-panel">
        {!traceId && <Empty icon={Activity} title="选择一条 Trace">查看完整的 Agent 调用时间线和检索分数。</Empty>}
        {traceDetail.data && <>
          <div className="trace-summary card"><div><h2>{traceDetail.data.trace.query}</h2><p>{traceDetail.data.trace.final_answer}</p></div>
            <div className="trace-stats"><span><Clock3 size={16} />{traceDetail.data.trace.duration_ms} ms</span><span>Prompt {traceDetail.data.trace.prompt_tokens}</span><span>Completion {traceDetail.data.trace.completion_tokens}</span><strong>Total {traceDetail.data.trace.total_tokens} tokens</strong></div>
          </div>
          <section className="timeline"><h2>执行时间线</h2>
            {(traceDetail.data.spans ?? []).map(span => <article className="timeline-item card" key={span.id}>
              <span className="timeline-marker"><Icon icon={GitBranch} size={16} /></span>
              <div className="timeline-heading"><div><span className="span-type">{span.span_type}</span><h3>{span.name}</h3></div><span>{span.duration_ms} ms</span></div>
              <small>步骤 {span.seq + 1}{span.iteration ? ` · 第 ${span.iteration} 轮` : ''} · {span.status}</small>
              {span.error_message && <Notice error>{span.error_message}</Notice>}
              {span.span_type.toLowerCase().includes('retriev') || span.name.toLowerCase().includes('search')
                ? <RetrievalTable span={span} />
                : <Disclosure title="查看入参与出参"><div className="trace-io"><div><strong>入参</strong><JsonValue value={span.input_data} /></div><div><strong>出参</strong><JsonValue value={span.output_data} /></div></div></Disclosure>}
            </article>)}
          </section>
        </>}
      </section>
    </div>}

    {createDataset && <Sheet title="导入或新建评测集" onClose={() => setCreateDataset(false)}>
      <form className="stack" onSubmit={event => void createDataSet(event)}>
        <Field label="知识库"><select name="kb_id" required defaultValue=""><option value="" disabled>选择目标知识库</option>
          {(knowledge.data ?? []).map(kb => <option key={kb.id} value={kb.id}>{kb.name}</option>)}</select></Field>
        <Field label="数据集名称"><input name="name" required placeholder="例如：产品手册问答" /></Field>
        <Field label="说明"><input name="description" /></Field>
        <Field label="JSON 测试用例"><textarea name="cases" rows={10} required defaultValue={JSON.stringify(exampleCases, null, 2)} /></Field>
        <label className="file-import"><Icon icon={FileUp} /><span>从 JSON 文件导入用例</span><input type="file" accept="application/json,.json" onChange={async event => {
          const input = event.currentTarget
          const form = input.form
          const file = input.files?.[0]
          if (!file) return
          const fileText = await file.text()
          const textarea = form?.elements.namedItem('cases') as HTMLTextAreaElement | null
          if (textarea) textarea.value = fileText
        }} /></label>
        <Button variant="plain" onClick={() => {
          const textarea = document.querySelector<HTMLTextAreaElement>('[name="cases"]')
          if (textarea) textarea.value = JSON.stringify(exampleCases, null, 2)
        }}>填入用例示例</Button>
        <Notice error>{action.error}</Notice>
        <div className="actions end"><Button onClick={() => setCreateDataset(false)}>取消</Button><Button variant="primary" type="submit" disabled={action.busy}>保存测试集</Button></div>
      </form>
    </Sheet>}
  </section>
}
