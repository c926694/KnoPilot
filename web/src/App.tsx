import { useSyncExternalStore } from 'react'
import { NavLink, Navigate, Route, Routes } from 'react-router'
import { Activity, Blocks, Brain, LibraryBig, LogOut, MessagesSquare, Settings2 } from 'lucide-react'
import { getToken, setToken, watchToken } from './api/client'
import { useApi } from './api/hooks'
import type { User } from './api/types'
import { Icon, IconButton } from './components/ui'
import { AuthPage } from './pages/AuthPage'
import { ChatPage } from './pages/ChatPage'
import { EvalTracePage } from './pages/EvalTracePage'
import { KnowledgePage } from './pages/KnowledgePage'
import { MemoryPage } from './pages/MemoryPage'
import { SettingsPage } from './pages/SettingsPage'

const navigation = [
  { path: '/chat', name: '对话', icon: MessagesSquare },
  { path: '/knowledge', name: '知识库', icon: LibraryBig },
  { path: '/memory', name: '长期记忆', icon: Brain },
  { path: '/evaluation', name: '评测与追踪', icon: Activity },
  { path: '/settings', name: '集成与设置', icon: Settings2 },
]

export function Brand({ iconOnly = false }: { iconOnly?: boolean }) {
  return <div className="brand">
    <span className="brand-icon"><Icon icon={Blocks} size={21} /></span>
    {!iconOnly && <span>KnoPilot</span>}
  </div>
}

function Navigation({ mobile = false }: { mobile?: boolean }) {
  return <nav aria-label="主导航" className={mobile ? 'tabbar glass' : 'sidebar-nav'}>
    {navigation.map(item => <NavLink className="nav-item" key={item.path} to={item.path}>
      <Icon icon={item.icon} size={mobile ? 21 : 18} /><span>{item.name}</span>
    </NavLink>)}
  </nav>
}

function Workspace() {
  const { data } = useApi<User | { user: User; tenant?: { name: string } }>('/auth/me')
  const user = data && ('user' in data ? data.user : data)
  const tenantName = data && 'tenant' in data ? data.tenant?.name : user?.tenant_id

  return <div className="workspace">
    <a href="#main" className="skip-link">跳转到主要内容</a>
    <aside className="sidebar glass">
      <Brand />
      <Navigation />
      <footer className="sidebar-footer"><span className="user-avatar">{user?.username.slice(0, 1).toUpperCase() ?? 'K'}</span>
        <div><strong>{user?.username ?? '当前账号'}</strong><span>{tenantName ?? '工作空间'}</span></div>
        <IconButton icon={LogOut} label="退出登录" onClick={() => setToken(null)} />
      </footer>
    </aside>
    <div className="workarea">
      <header className="toolbar glass">
        <div className="toolbar-brand"><Brand iconOnly /></div>
        <span>{tenantName ?? 'KnoPilot 工作空间'}</span>
        <div className="toolbar-logout"><IconButton icon={LogOut} label="退出登录" onClick={() => setToken(null)} /></div>
      </header>
      <main id="main" tabIndex={-1}>
        <Routes>
          <Route path="/chat" element={<ChatPage />} />
          <Route path="/knowledge" element={<KnowledgePage />} />
          <Route path="/memory" element={<MemoryPage />} />
          <Route path="/evaluation" element={<EvalTracePage />} />
          <Route path="/settings" element={<SettingsPage />} />
          <Route path="*" element={<Navigate to="/chat" replace />} />
        </Routes>
      </main>
    </div>
    <Navigation mobile />
  </div>
}

export function App() {
  const token = useSyncExternalStore(watchToken, getToken)
  return token ? <Workspace key={token} /> : <AuthPage />
}
