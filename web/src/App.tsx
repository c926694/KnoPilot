import { lazy, Suspense, useEffect, useState, useSyncExternalStore } from 'react'
import type { FormEvent } from 'react'
import { Link, NavLink, Navigate, Route, Routes, useLocation, useNavigate } from 'react-router'
import { Activity, Brain, Check, LibraryBig, LogOut, Menu, MessageSquare, PanelLeftClose, PanelLeftOpen, Pencil, Plus, Search, Settings2, Trash2, X } from 'lucide-react'
import { api, getToken, setToken, watchToken } from './api/client'
import { useAction, useApi } from './api/hooks'
import type { Session, User } from './api/types'
import { Brand } from './components/Brand'
import { CommandPalette } from './components/CommandPalette'
import type { CommandItem } from './components/CommandPalette'
import { ThemeControl } from './components/ThemeControl'
import { ConfirmSheet, Icon, IconButton, Notice } from './components/ui'
import { WorkspaceResourcesProvider, useWorkspaceResources } from './context/WorkspaceResources'
import { AuthPage } from './pages/AuthPage'
import { ChatPage } from './pages/ChatPage'

const KnowledgePage = lazy(() => import('./pages/KnowledgePage').then(module => ({ default: module.KnowledgePage })))
const MemoryPage = lazy(() => import('./pages/MemoryPage').then(module => ({ default: module.MemoryPage })))
const EvalTracePage = lazy(() => import('./pages/EvalTracePage').then(module => ({ default: module.EvalTracePage })))
const SettingsPage = lazy(() => import('./pages/SettingsPage').then(module => ({ default: module.SettingsPage })))

const navigation = [
  { path: '/knowledge', name: '知识库', icon: LibraryBig },
  { path: '/memory', name: '长期记忆', icon: Brain },
  { path: '/evaluation', name: '评测与追踪', icon: Activity },
  { path: '/settings', name: '集成与设置', icon: Settings2 },
]

const sessionPath = (id: string) => `/chat/${encodeURIComponent(id)}`
const isMac = /Mac|iPhone|iPad/.test(navigator.platform)
const searchShortcut = isMac ? '⌘K' : 'Ctrl+K'

function SessionHistory({ onNavigate }: { onNavigate: () => void }) {
  const { sessions } = useWorkspaceResources()
  const { pathname } = useLocation()
  const navigate = useNavigate()
  const [editing, setEditing] = useState<Session>()
  const [deleting, setDeleting] = useState<Session>()
  const action = useAction()

  function rename(event: FormEvent<HTMLFormElement>, session: Session) {
    event.preventDefault()
    const title = String(new FormData(event.currentTarget).get('title')).trim()
    if (!title) return
    void action.run(async () => {
      await api(`/sessions/${encodeURIComponent(session.id)}`, { method: 'PUT', body: { title } })
      sessions.refresh()
      setEditing(undefined)
    })
  }

  async function deleteSession(session: Session) {
    await api(`/sessions/${encodeURIComponent(session.id)}`, { method: 'DELETE' })
    if (pathname === sessionPath(session.id)) navigate('/chat', { replace: true })
    sessions.refresh()
    setDeleting(undefined)
  }

  return <section className="session-history" aria-labelledby="history-heading">
    <h2 id="history-heading">历史会话</h2>
    <div className="session-list">
      <Notice error>{sessions.error || action.error}</Notice>
      {sessions.loading && <p className="session-empty">正在读取会话…</p>}
      {sessions.data?.length === 0 && <p className="session-empty">暂无历史会话</p>}
      {(sessions.data ?? []).map(session => <div className="session-row" key={session.id}>
        {editing?.id === session.id ? <form className="session-edit" onSubmit={event => rename(event, session)}>
          <input autoFocus required name="title" aria-label="会话名称" defaultValue={session.title} disabled={action.busy}
            onFocus={event => event.target.select()} onKeyDown={event => {
              if (event.key === 'Escape') { event.stopPropagation(); setEditing(undefined); action.clearError() }
            }} />
          <IconButton type="submit" icon={Check} label="保存会话名称" disabled={action.busy} />
          <IconButton icon={X} label="取消重命名" disabled={action.busy} onClick={() => { setEditing(undefined); action.clearError() }} />
        </form> : <>
          <NavLink to={sessionPath(session.id)} end onClick={onNavigate} title={session.title || '新对话'}>
            <Icon icon={MessageSquare} size={15} /><span>{session.title || '新对话'}</span>
          </NavLink>
          <div className="session-actions">
            <IconButton icon={Pencil} label={`重命名会话 ${session.title || '新对话'}`} onClick={() => { action.clearError(); setEditing(session) }} />
            <IconButton icon={Trash2} label={`删除会话 ${session.title || '新对话'}`} onClick={() => setDeleting(session)} />
          </div>
        </>}
      </div>)}
    </div>
    {deleting && <ConfirmSheet title="删除会话" onClose={() => setDeleting(undefined)} onConfirm={() => deleteSession(deleting)}>
      确认删除“{deleting.title || '新对话'}”及其中的消息？
    </ConfirmSheet>}
  </section>
}

function Workspace() {
  const { data } = useApi<User | { user: User; tenant?: { name: string } }>('/auth/me')
  const { sessions, knowledge } = useWorkspaceResources()
  const [collapsed, setCollapsed] = useState(() => localStorage.getItem('knopilot.sidebar') === 'collapsed')
  const [mobileOpen, setMobileOpen] = useState(false)
  const [searchOpen, setSearchOpen] = useState(false)
  const navigate = useNavigate()
  const user = data && ('user' in data ? data.user : data)
  const tenantName = data && 'tenant' in data ? data.tenant?.name : user?.tenant_id

  useEffect(() => {
    function handleShortcut(event: KeyboardEvent) {
      if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 'k') {
        event.preventDefault()
        if (!event.repeat) setSearchOpen(open => !open)
      }
      if (event.key === 'Escape' && !searchOpen) setMobileOpen(false)
    }

    window.addEventListener('keydown', handleShortcut)
    return () => window.removeEventListener('keydown', handleShortcut)
  }, [searchOpen])

  const commands: CommandItem[] = [
    { path: '/chat', name: '新对话', icon: Plus, type: '功能' },
    ...navigation.map(item => ({ ...item, type: '功能' as const })),
    ...(knowledge.data ?? []).map(item => ({
      path: `/knowledge/${encodeURIComponent(item.id)}`, name: item.name, icon: LibraryBig, type: '知识库' as const, description: item.description,
    })),
    ...(sessions.data ?? []).map(item => ({
      path: sessionPath(item.id), name: item.title || '新对话', icon: MessageSquare, type: '会话' as const,
    })),
  ]

  function toggleSidebar() {
    localStorage.setItem('knopilot.sidebar', collapsed ? 'expanded' : 'collapsed')
    setCollapsed(!collapsed)
  }

  function closeDrawer() {
    setMobileOpen(false)
  }

  return <div className={`workspace ${collapsed ? 'sidebar-collapsed' : ''} ${mobileOpen ? 'sidebar-open' : ''}`}>
    <a href="#main" className="skip-link">跳转到主要内容</a>
    <header className="mobile-toolbar">
      <IconButton icon={Menu} label="打开导航" onClick={() => setMobileOpen(true)} aria-controls="workspace-sidebar" aria-expanded={mobileOpen} />
      <Brand />
      <IconButton icon={Search} label="快捷搜索" onClick={() => setSearchOpen(true)} />
    </header>
    {mobileOpen && <button type="button" className="mobile-scrim" aria-label="关闭导航" onClick={closeDrawer} />}
    <aside className="sidebar" id="workspace-sidebar">
      <div className="sidebar-header">
        <Link to="/chat" aria-label="KnoPilot 首页" onClick={closeDrawer}><Brand /></Link>
        <div className="sidebar-controls">
          <button type="button" className="sidebar-search" aria-label={`快捷搜索 ${searchShortcut}`} title={`快捷搜索 ${searchShortcut}`} onClick={() => setSearchOpen(true)}>
            <Icon icon={Search} size={16} /><kbd>{searchShortcut}</kbd>
          </button>
          <IconButton icon={collapsed ? PanelLeftOpen : PanelLeftClose} label={collapsed ? '展开侧栏' : '收起侧栏'} className="desktop-sidebar-toggle" onClick={toggleSidebar} />
          <IconButton icon={X} label="关闭侧栏" className="mobile-sidebar-close" onClick={closeDrawer} />
        </div>
      </div>
      <Link className="new-chat" to="/chat" aria-label="新对话" title="新对话" onClick={closeDrawer}>
        <Icon icon={Plus} size={19} /><span className="sidebar-copy">新对话</span>
      </Link>
      <nav aria-label="主导航" className="sidebar-nav">
        {navigation.map(item => <NavLink className="nav-item" key={item.path} to={item.path} aria-label={item.name} title={item.name} onClick={closeDrawer}>
          <Icon icon={item.icon} size={18} /><span className="sidebar-copy">{item.name}</span>
        </NavLink>)}
      </nav>
      <SessionHistory onNavigate={closeDrawer} />
      <footer className="sidebar-footer">
        <ThemeControl />
        <div className="sidebar-user">
          <span className="user-avatar" aria-hidden="true">{user?.username.slice(0, 1).toUpperCase() ?? 'K'}</span>
          <div className="sidebar-copy"><strong>{user?.username ?? '当前账号'}</strong><span>{tenantName ?? '工作空间'}</span></div>
          <IconButton icon={LogOut} label="退出登录" onClick={() => setToken(null)} />
        </div>
      </footer>
    </aside>
    <main className="workarea" id="main" tabIndex={-1}>
      <Suspense fallback={<p className="page-content muted" role="status">正在打开页面…</p>}><Routes>
        <Route path="/chat/:sessionId?" element={<ChatPage />} />
        <Route path="/knowledge/:kbId?" element={<KnowledgePage />} />
        <Route path="/memory" element={<MemoryPage />} />
        <Route path="/evaluation" element={<EvalTracePage />} />
        <Route path="/settings" element={<SettingsPage />} />
        <Route path="*" element={<Navigate to="/chat" replace />} />
      </Routes></Suspense>
    </main>
    {searchOpen && <CommandPalette items={commands} onClose={() => setSearchOpen(false)} onSelect={path => {
      navigate(path)
      closeDrawer()
      setSearchOpen(false)
    }} />}
  </div>
}

export function App() {
  const token = useSyncExternalStore(watchToken, getToken)
  return token ? <WorkspaceResourcesProvider key={token}><Workspace /></WorkspaceResourcesProvider> : <AuthPage />
}
