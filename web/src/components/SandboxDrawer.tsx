import { useState } from 'react'
import { FileText, Folder, FolderOpen, History, Play, RefreshCw, Trash2 } from 'lucide-react'
import { api } from '../api/client'
import { useAction, useApi } from '../api/hooks'
import type { SandboxExecution, SandboxExecResult, SandboxFileEntry } from '../api/types'
import { Button, ConfirmSheet, Disclosure, Empty, Field, Icon, Json, Notice, Segmented, Sheet } from './ui'

const tabs = [['terminal', '终端执行'], ['files', '工作区文件'], ['audit', '执行审计']] as const
const statuses = { ok: '成功', blocked: '已拦截', timeout: '超时', error: '失败' }

function Outcome({ result }: { result: SandboxExecution | SandboxExecResult }) {
  return <div className="extension-heading"><span className={'extension-tag ' + result.status}>{statuses[result.status]}</span>
    <small>退出码 {result.exit_code} · {result.duration_ms} ms</small></div>
}

function FileTree({ path, folder, selected, select }: {
  path: string; folder: string; selected: string; select: (file: string) => void
}) {
  const files = useApi<SandboxFileEntry[]>(path + (folder ? '?path=' + encodeURIComponent(folder) : ''))
  const [expanded, setExpanded] = useState<string[]>([])
  if (files.error) return <Notice error>无法读取目录：{files.error}</Notice>
  if (files.loading) return <small>正在读取目录…</small>
  if (!files.data?.length) return folder ? <small>空目录</small> : <Empty icon={FolderOpen} title="工作区暂无文件" />
  return <ul className="sandbox-tree">{files.data.map(file => {
    const open = expanded.includes(file.path)
    return <li key={file.path}>
      <button type="button" title={file.path + ' · ' + new Date(file.mod_time).toLocaleString()} aria-current={selected === file.path}
        aria-expanded={file.is_dir ? open : undefined} onClick={() => {
          if (!file.is_dir) select(file.path)
          else setExpanded(open ? expanded.filter(item => item !== file.path) : [...expanded, file.path])
        }}><Icon icon={file.is_dir ? open ? FolderOpen : Folder : FileText} size={16} />{file.path.split('/').at(-1)}
        {!file.is_dir && <small>{file.size.toLocaleString()} B</small>}
      </button>
      {open && <FileTree path={path} folder={file.path} selected={selected} select={select} />}
    </li>
  })}</ul>
}

function WorkspaceFiles({ path }: { path: string }) {
  const [file, select] = useState('')
  const preview = useApi<{ content: string }>(file ? path + '/content?path=' + encodeURIComponent(file) : null)
  return <><FileTree path={path} folder="" selected={file} select={select} />
    <Notice error>{preview.error}</Notice>
    {preview.loading && <small>正在读取文件…</small>}
    {preview.data && <div className="extension-card"><strong>{file}</strong><Json data={preview.data.content || '空文件'} /></div>}
  </>
}

function Audit({ path }: { path: string }) {
  const history = useApi<SandboxExecution[]>(path)
  if (history.error) return <Notice error>无法读取执行记录：{history.error}</Notice>
  if (history.loading) return <small>正在读取执行记录…</small>
  if (!history.data?.length) return <Empty icon={History} title="暂无执行记录" />
  return <div className="extension-list">{history.data.map(entry => <article key={entry.id} className="extension-card">
    <div className="extension-heading"><strong>{entry.tool_name}</strong><small>{new Date(entry.created_at).toLocaleString()}</small></div>
    <code>{entry.command || entry.target_path || entry.work_dir}</code>
    <Outcome result={entry} />
    <Notice error>{entry.error_message}</Notice>
    {(entry.stdout_preview || entry.stderr_preview) && <Disclosure title="输出预览"><Json data={[entry.stdout_preview, entry.stderr_preview].filter(Boolean).join('\n')} /></Disclosure>}
  </article>)}</div>
}

export function SandboxDrawer({ path, onClose }: { path: string; onClose: () => void }) {
  const [tab, setTab] = useState<typeof tabs[number][0]>('terminal')
  const [command, setCommand] = useState('')
  const [workDir, setWorkDir] = useState('')
  const [result, setResult] = useState<SandboxExecResult>()
  const [reset, setReset] = useState(false)
  const [revision, setRevision] = useState(0)
  const action = useAction()
  return <Sheet drawer title="沙箱工作区" onClose={onClose}>
    <div className="extension-heading"><Segmented label="沙箱工具" options={tabs} value={tab} onChange={setTab} />
      {tab !== 'terminal' && <Button variant="plain" aria-label="刷新" icon={RefreshCw} onClick={() => setRevision(revision + 1)} />}
    </div>
    {tab === 'terminal' && <form className="extension-list" onSubmit={event => {
      event.preventDefault()
      setResult(undefined)
      void action.run(async () => {
        setResult(await api<SandboxExecResult>(path + '/exec', { method: 'POST', body: { command, work_dir: workDir.trim() } }))
        setRevision(value => value + 1)
      })
    }}>
      <Field label="Shell 命令"><textarea className="sandbox-command" rows={5} spellCheck={false} placeholder="输入命令，例如 pwd" value={command} onChange={event => setCommand(event.target.value)} /></Field>
      <Field label="工作目录（选填）"><input placeholder="默认使用工作区根目录" value={workDir} onChange={event => setWorkDir(event.target.value)} /></Field>
      <div className="extension-heading"><Button variant="plain" disabled={action.busy} icon={Trash2} onClick={() => setReset(true)}>清空重置沙箱</Button>
        <Button type="submit" variant="primary" icon={Play} disabled={!command.trim() || action.busy}>{action.busy ? '执行中…' : '执行'}</Button></div>
      <Notice error>{action.error}</Notice>
      {result && <div className="extension-card"><Outcome result={result} /><Notice error>{result.error_message}</Notice>
        <small>stdout</small><Json data={result.stdout || '无标准输出'} />
        <small>stderr</small><Json data={result.stderr || '无错误输出'} />
      </div>}
    </form>}
    {tab === 'files' && <WorkspaceFiles key={revision} path={path + '/files'} />}
    {tab === 'audit' && <Audit key={revision} path={path + '/executions'} />}
    {reset && <ConfirmSheet title="清空重置沙箱" onClose={() => setReset(false)} onConfirm={async () => {
      await api(path, { method: 'DELETE' })
      setCommand(''); setWorkDir(''); setResult(undefined); action.clearError(); setReset(false)
    }}>将删除本会话的工作区文件和执行记录，删除后无法恢复。</ConfirmSheet>}
  </Sheet>
}
