import { useState } from 'react'
import type { FormEvent } from 'react'
import { ArrowRight } from 'lucide-react'
import { Brand } from '../App'
import { api, setToken } from '../api/client'
import { useAction } from '../api/hooks'
import type { AuthResult } from '../api/types'
import { Button, Field, Notice, Segmented } from '../components/ui'

export function AuthPage() {
  const [mode, setMode] = useState<'login' | 'register'>('login')
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [tenant, setTenant] = useState('')
  const action = useAction()
  const registering = mode === 'register'

  function submit(event: FormEvent) {
    event.preventDefault()
    void action.run(async () => {
      const body = { username, password, ...(tenant.trim() ? { [registering ? 'tenant_name' : 'tenant_id']: tenant.trim() } : {}) }
      const result = await api<AuthResult>(`/auth/${mode}`, { method: 'POST', body, public: true })
      setToken(result.token)
    })
  }

  return <main className="auth-layout">
    <section className="auth-card card" aria-labelledby="auth-title">
      <Brand />
      <h1 id="auth-title">{registering ? '创建账号' : '登录工作空间'}</h1>
      <Segmented label="账号操作" value={mode} options={[[ 'login', '登录' ], [ 'register', '注册' ]]}
        onChange={value => { setMode(value); setTenant(''); action.clearError() }} />
      <form className="stack" onSubmit={submit}>
        <Field label="账号"><input required autoComplete="username" value={username} onChange={event => setUsername(event.target.value)} /></Field>
        <Field label="密码"><input required type="password" autoComplete={registering ? 'new-password' : 'current-password'}
          value={password} onChange={event => setPassword(event.target.value)} /></Field>
        <Field label={registering ? '新工作空间名称（选填）' : '工作空间 ID（选填）'}>
          <input value={tenant} onChange={event => setTenant(event.target.value)} placeholder={registering ? '留空使用默认空间' : 'default'} />
        </Field>
        <Notice error>{action.error}</Notice>
        <Button variant="primary" type="submit" disabled={action.busy} icon={ArrowRight}>
          {action.busy ? '正在提交…' : registering ? '创建账号' : '登录'}
        </Button>
      </form>
      {!registering && <p className="auth-hint">默认测试账号 <code>admin</code> · 密码 <code>admin</code></p>}
    </section>
  </main>
}
