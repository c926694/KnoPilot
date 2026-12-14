import { useState } from 'react'
import type { FormEvent } from 'react'
import { Activity, Clipboard, Copy, Plus, Server, Settings2, Trash2 } from 'lucide-react'
import { api } from '../api/client'
import { useAction, useApi } from '../api/hooks'
import type { McpConfig, McpEndpoint, McpEndpointCreated, RuntimeStatus, ServiceName, TenantSettings } from '../api/types'
import { Button, ConfirmSheet, Empty, Field, Icon, IconButton, Notice, PageHeading, Sheet } from '../components/ui'
import { useWorkspaceResources } from '../context/WorkspaceResources'

const serviceFields: Record<ServiceName, { label: string; urlKey: string; modelKey: string; modelLabel: string; apiKey: string }> = {
  llm: { label: 'Chat LLM', urlKey: 'openai_base_url', modelKey: 'openai_chat_model', modelLabel: 'Model', apiKey: 'openai_api_key' },
  embedding: { label: 'Embedding', urlKey: 'embedding_api_url', modelKey: 'embedding_model', modelLabel: 'Model', apiKey: 'embedding_api_key' },
  rerank: { label: 'Rerank', urlKey: 'rerank_api_url', modelKey: 'rerank_model', modelLabel: 'Model', apiKey: 'rerank_api_key' },
  vlm: { label: 'VLM PDF 解析', urlKey: 'vlm_api_url', modelKey: 'vlm_model', modelLabel: 'Model', apiKey: 'vlm_api_key' },
  web_search: { label: 'Web Search', urlKey: 'web_search_api_url', modelKey: 'web_search_provider', modelLabel: 'Provider', apiKey: 'web_search_api_key' },
}

const toolOptions = [
  { id: 'search_knowledge', name: '搜索知识库' },
  { id: 'list_documents', name: '列出文档' },
  { id: 'read_document', name: '读取文档' },
]

const serviceList: ServiceName[] = ['llm', 'embedding', 'rerank', 'vlm', 'web_search']
const modelSources: Record<string, string> = { tenant: '租户配置', env: '环境变量', local: '本地内置' }
const embeddingModes: Record<string, string> = { local: '本地内置', remote: '远程服务' }

function RuntimeModels({ data, loading, status, error }: ReturnType<typeof useApi<RuntimeStatus>>) {
  const items = data && [
    { name: 'Chat', value: data.chat_model || '未配置', detail: modelSources[data.chat_source] ?? data.chat_source, enabled: data.chat_configured },
    { name: 'Embedding', value: data.embedding_model, detail: embeddingModes[data.embedding_mode] ?? data.embedding_mode, enabled: true },
    { name: 'Rerank', value: modelSources[data.rerank_source] ?? data.rerank_source, enabled: data.rerank_configured || data.rerank_source === 'local' },
    { name: 'VLM', value: data.vlm_configured ? '已配置' : '未配置', enabled: data.vlm_configured },
    { name: '联网搜索', value: data.web_search_configured ? '已配置' : '未配置', enabled: data.web_search_configured },
  ]

  return <section className="runtime-card card" aria-labelledby="runtime-heading">
    <div className="section-heading"><h2 id="runtime-heading"><Icon icon={Activity} />当前运行时模型状态</h2></div>
    {loading && <p className="muted" role="status">正在读取模型状态…</p>}
    {status === 404 && <p className="muted">当前服务版本暂未提供运行时模型状态。</p>}
    {status !== 404 && <Notice error>{error}</Notice>}
    {items && <dl className="runtime-models">{items.map(item => <div key={item.name}>
      <dt><i className={item.enabled ? 'runtime-enabled' : ''} />{item.name}</dt>
      <dd><strong>{item.value}</strong>{item.detail && <small>{item.detail}</small>}</dd>
    </div>)}</dl>}
    {data?.chat_base_url && <p className="runtime-address">Chat Base URL <code>{data.chat_base_url}</code></p>}
  </section>
}

export function SettingsPage() {
  const { knowledge } = useWorkspaceResources()
  const endpoints = useApi<McpEndpoint[]>('/mcp/endpoints')
  const settings = useApi<TenantSettings>('/tenant/settings')
  const runtime = useApi<RuntimeStatus>('/tenant/runtime-status')
  const [editing, setEditing] = useState<McpEndpoint | null | undefined>()
  const [deleting, setDeleting] = useState<McpEndpoint>()
  const [created, setCreated] = useState<McpEndpointCreated>()
  const [copied, setCopied] = useState(false)
  const [settingsSaved, setSettingsSaved] = useState(false)
  const action = useAction()

  async function saveEndpoint(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (editing === undefined) return
    const form = new FormData(event.currentTarget)
    const config: McpConfig = {
      name: String(form.get('name')).trim(),
      allowed_kb_ids: form.getAll('allowed_kb_ids').map(String),
      allowed_tools: form.getAll('allowed_tools').map(String),
      rate_limit_per_minute: Number(form.get('rate_limit_per_minute')),
      enabled: form.get('enabled') === 'on',
    }
    await action.run(async () => {
      if (editing) {
        await api(`/mcp/endpoints/${encodeURIComponent(editing.id)}`, { method: 'PUT', body: config })
        setEditing(undefined)
      } else {
        const result = await api<McpEndpointCreated>('/mcp/endpoints', { method: 'POST', body: config })
        setCreated(result)
        setEditing(undefined)
      }
      endpoints.refresh()
    })
  }

  async function deleteEndpoint() {
    if (!deleting) return
    await api(`/mcp/endpoints/${encodeURIComponent(deleting.id)}`, { method: 'DELETE' })
    setDeleting(undefined)
    endpoints.refresh()
  }

  async function saveSettings(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    setSettingsSaved(false)
    const form = new FormData(event.currentTarget)
    const payload: TenantSettings = {}
    for (const service of serviceList) {
      const spec = serviceFields[service]
      payload[spec.urlKey] = String(form.get(spec.urlKey) ?? '').trim()
      payload[spec.modelKey] = String(form.get(spec.modelKey) ?? '').trim()
      const apiKey = String(form.get(spec.apiKey) ?? '').trim()
      if (apiKey) payload[spec.apiKey] = apiKey
    }
    await action.run(async () => {
      await api('/tenant/settings', { method: 'PUT', body: payload })
      settings.refresh()
      runtime.refresh()
      setSettingsSaved(true)
    })
  }

  async function copyValue(value: string) {
    await action.run(async () => {
      await navigator.clipboard.writeText(value)
      setCopied(true)
      window.setTimeout(() => setCopied(false), 1600)
    })
  }

  return <section className="page-content">
    <PageHeading title="集成与设置">配置 MCP 访问范围和租户模型服务</PageHeading>
    <RuntimeModels {...runtime} />
    <Notice error>{endpoints.error || settings.error || knowledge.error || action.error}</Notice>
    <section className="settings-section">
      <div className="section-heading"><div><h2><Icon icon={Server} /> MCP Server</h2><p>为 MCP 客户端配置可以访问的知识库和工具。</p></div>
        <Button variant="primary" icon={Plus} onClick={() => { action.clearError(); setEditing(null) }}>创建端点</Button></div>
      {(endpoints.data ?? []).length === 0 && !endpoints.loading && <Empty icon={Server} title="尚未创建 MCP 端点">为客户端建立一个受限的知识库访问入口。</Empty>}
      <div className="endpoint-list">
        {(endpoints.data ?? []).map(endpoint => <article className="endpoint-card card" key={endpoint.id}>
          <div className="endpoint-main"><span className={`endpoint-state ${endpoint.enabled ? 'is-enabled' : ''}`}><i />{endpoint.enabled ? '已启用' : '已停用'}</span>
            <h3>{endpoint.name}</h3><small>{endpoint.api_key_prefix ? `${endpoint.api_key_prefix}… · ` : ''}每分钟 {endpoint.rate_limit_per_minute} 次</small>
            <div className="endpoint-tags">{endpoint.allowed_tools.map(tool => <span key={tool}>{toolOptions.find(item => item.id === tool)?.name ?? tool}</span>)}</div>
          </div><div className="actions"><Button variant="plain" onClick={() => { action.clearError(); setEditing(endpoint) }}>配置</Button>
            <IconButton label={`删除端点 ${endpoint.name}`} icon={Trash2} onClick={() => setDeleting(endpoint)} /></div>
        </article>)}
      </div>
    </section>

    <section className="settings-section model-settings">
      <div className="section-heading"><div><h2><Icon icon={Settings2} /> 模型与外部服务</h2><p>为当前租户设置服务地址、模型与 API Key。</p></div></div>
      <form className="service-grid" key={JSON.stringify(settings.data ?? {})} onSubmit={event => void saveSettings(event)} onChange={() => setSettingsSaved(false)}>
        {serviceList.map(service => {
          const spec = serviceFields[service]
          const hasStoredKey = Boolean(settings.data?.[spec.apiKey])
          return <article className="service-card card" key={service}>
            <h3>{spec.label}</h3>
            <Field label="Base URL"><input name={spec.urlKey} defaultValue={settings.data?.[spec.urlKey] ?? ''} placeholder="留空使用内置服务或环境变量" /></Field>
            <Field label={spec.modelLabel}><input name={spec.modelKey} defaultValue={settings.data?.[spec.modelKey] ?? ''} placeholder={service === 'web_search' ? '服务提供方' : '模型名称'} /></Field>
            <Field label="API Key"><input name={spec.apiKey} type="password" defaultValue="" placeholder={hasStoredKey ? '已配置密钥，留空保持不变' : '输入服务密钥'} autoComplete="new-password" /></Field>
          </article>
        })}
        <div className="settings-save"><Notice>{settingsSaved && '已保存服务配置。'}</Notice><Button variant="primary" type="submit" disabled={action.busy || settings.loading || Boolean(settings.error)}>保存服务配置</Button></div>
      </form>
    </section>

    {editing !== undefined && <Sheet title={editing ? '配置 MCP 端点' : '创建 MCP 端点'} onClose={() => setEditing(undefined)}>
      <form className="stack" onSubmit={event => void saveEndpoint(event)}>
        <Field label="端点名称"><input name="name" required defaultValue={editing?.name ?? ''} placeholder="例如：产品资料助手" /></Field>
        <fieldset className="choices"><legend>授权知识库</legend>{(knowledge.data ?? []).map(item => <label className="choice" key={item.id}>
          <input type="checkbox" name="allowed_kb_ids" value={item.id} defaultChecked={editing?.allowed_kb_ids.includes(item.id) ?? false} /><span>{item.name}</span>
        </label>)}{knowledge.data?.length === 0 && <p className="muted">没有可授权的知识库</p>}</fieldset>
        <div className="field-label"><span>允许使用的工具</span><div className="inline-checks">{toolOptions.map(tool => <label key={tool.id}><input type="checkbox" name="allowed_tools" value={tool.id} defaultChecked={editing?.allowed_tools.includes(tool.id) ?? true} />{tool.name}</label>)}</div></div>
        <Field label="每分钟请求上限"><input type="number" min="1" required name="rate_limit_per_minute" defaultValue={editing?.rate_limit_per_minute ?? 60} /></Field>
        <label className="inline-check"><input type="checkbox" name="enabled" defaultChecked={editing?.enabled ?? true} />启用端点</label>
        <Notice error>{action.error}</Notice>
        <div className="actions end"><Button onClick={() => setEditing(undefined)}>取消</Button><Button variant="primary" type="submit" disabled={action.busy}>保存端点</Button></div>
      </form>
    </Sheet>}

    {created && <Sheet title="端点已创建" onClose={() => setCreated(undefined)}>
      <Notice>API Key 仅在创建后显示一次，请立即复制并保存。</Notice>
      <Field label="API Key"><div className="copy-field"><code>{created.api_key}</code><IconButton label="复制 API Key" icon={Clipboard} onClick={() => void copyValue(created.api_key)} /></div></Field>
      <div className="config-snippet"><div className="snippet-heading"><strong>MCP 客户端配置</strong><Button variant="plain" icon={Copy} onClick={() => void copyValue(JSON.stringify({ mcpServers: { [created.name]: { url: `${window.location.origin}/mcp/${created.id}`, headers: { 'X-API-Key': created.api_key } } } }, null, 2))}>{copied ? '已复制' : '复制配置'}</Button></div>
        <pre className="json">{JSON.stringify({ mcpServers: { [created.name]: { url: `${window.location.origin}/mcp/${created.id}`, headers: { 'X-API-Key': created.api_key } } } }, null, 2)}</pre>
      </div>
      <div className="actions end"><Button variant="primary" onClick={() => setCreated(undefined)}>完成</Button></div>
    </Sheet>}

    {deleting && <ConfirmSheet title="删除 MCP 端点" onClose={() => setDeleting(undefined)} onConfirm={deleteEndpoint}>
      确认删除“{deleting.name}”端点？使用该端点的客户端将无法继续连接。
    </ConfirmSheet>}
  </section>
}
