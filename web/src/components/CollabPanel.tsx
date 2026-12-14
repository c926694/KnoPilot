import { Network, OctagonX } from 'lucide-react'
import { api } from '../api/client'
import { useAction } from '../api/hooks'
import type { CollabRun, CollabSnapshot, StreamEvent, StreamPayloads } from '../api/types'
import { Button, Disclosure, Empty, Notice } from './ui'

export type CollabEvent = Extract<StreamEvent, { type: `agent_${string}` }>
type Run = Pick<CollabRun, 'id' | 'task_name' | 'group_id' | 'status'> & Partial<CollabRun>
const labels = { queued: '排队中', running: '运行中', succeeded: '已完成', failed: '失败', interrupted: '已中止' }

export function combineAgents(events: CollabEvent[], history?: CollabSnapshot) {
  const runs = new Map<string, Run>((history?.runs ?? []).map(run => [run.id, run]))
  const messages: StreamPayloads['agent_message'][] = [...(history?.messages ?? [])]
  for (const event of events) {
    if (event.type === 'agent_message') {
      const message = event.data
      if (!message.id || !messages.some(item => item.id === message.id)) messages.push(message)
    } else {
      const { run_id, ...update } = event.data
      runs.set(run_id, { ...runs.get(run_id), id: run_id, ...update })
    }
  }
  return { runs: [...runs.values()], messages }
}

export function CollabPanel({ path, data, refresh }: {
  path: string; data: ReturnType<typeof combineAgents>; refresh: () => void
}) {
  const action = useAction()
  const { runs, messages } = data
  if (!runs.length && !messages.length) return <Empty icon={Network} title="暂无协作记录">开启多 Agent 协作后，可在这里查看子任务与消息。</Empty>
  return <section className="extension-list" aria-label="协作进度">
    <Notice error>{action.error}</Notice>
    {runs.map(run => {
      const active = run.status === 'queued' || run.status === 'running'
      const tokens = run.prompt_tokens == null && run.completion_tokens == null ? '—' : (run.prompt_tokens ?? 0) + (run.completion_tokens ?? 0)
      return <article className="extension-card" key={run.id}>
        <div className="extension-heading"><strong>{run.task_name}</strong>
          <span className={'extension-tag ' + (active ? 'active' : run.status)}>{labels[run.status]}</span>
          {active && <Button variant="plain" icon={OctagonX} disabled={action.busy} onClick={() => void action.run(async () => {
            await api(path + '/' + encodeURIComponent(run.id) + '/interrupt', { method: 'POST' })
            refresh()
          })}>中止</Button>}
        </div>
        <small>{run.role && run.role + ' · '}{run.iterations ?? 0} 轮 · {run.duration_ms == null ? '计时中' : run.duration_ms + ' ms'} · {tokens} Token</small>
        {run.prompt && <Disclosure title="任务说明">{run.prompt}</Disclosure>}
        {run.result_summary && <p>{run.result_summary}</p>}
        <Notice error>{run.error_message}</Notice>
      </article>
    })}
    {!!messages.length && <div className="extension-timeline"><strong>协作消息</strong>
      {messages.map((message, i) => <article key={message.id ?? i}>
        <strong>{message.from_member} → {message.to_member}</strong>
        {message.created_at && <small> · {new Date(message.created_at).toLocaleTimeString()}</small>}
        <p>{message.content}</p>
      </article>)}
    </div>}
  </section>
}
