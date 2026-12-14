import { EventSourceParserStream } from 'eventsource-parser/stream'
import type { ChatStreamPayload, StreamEvent } from './types'

const tokenKey = 'knopilot.session'
const authChange = 'knopilot:auth-change'

export function getToken() {
  return localStorage.getItem(tokenKey)
}

export function setToken(token: string | null) {
  if (token) localStorage.setItem(tokenKey, token)
  else localStorage.removeItem(tokenKey)
  window.dispatchEvent(new Event(authChange))
}

export function watchToken(callback: () => void) {
  window.addEventListener(authChange, callback)
  window.addEventListener('storage', callback)
  return () => {
    window.removeEventListener(authChange, callback)
    window.removeEventListener('storage', callback)
  }
}

export function errorMessage(error: unknown) {
  return error instanceof Error ? error.message : String(error)
}

export class ApiError extends Error {
  constructor(message: string, readonly status: number) {
    super(message)
  }
}

interface RequestOptions {
  method?: string
  body?: object | FormData
  signal?: AbortSignal
  public?: boolean
  accept?: string
}

async function request(path: string, options: RequestOptions = {}) {
  const token = options.public ? null : getToken()
  const headers = new Headers({ Accept: options.accept ?? 'application/json' })
  if (token) headers.set('Authorization', `Bearer ${token}`)
  const multipart = options.body instanceof FormData
  if (options.body && !multipart) headers.set('Content-Type', 'application/json')
  const response = await fetch(`/api/v1${path}`, {
    method: options.method,
    body: multipart ? options.body as FormData : JSON.stringify(options.body),
    headers,
    signal: options.signal,
  })

  if (response.status === 401 && token && getToken() === token) setToken(null)
  if (!response.ok) {
    const message = response.headers.get('content-type')?.includes('application/json')
      ? (await response.json() as { error?: string }).error
      : undefined
    throw new ApiError(message ?? `请求失败（HTTP ${response.status}）`, response.status)
  }
  return response
}

export async function api<T = void>(path: string, options?: RequestOptions): Promise<T> {
  const response = await request(path, options)
  if (response.status === 204) return undefined as T
  const result: { data: T } = await response.json()
  return result.data
}

const eventTypes = new Set([
  'thinking', 'tool_call', 'tool_result', 'citation', 'compaction', 'hitl_request', 'hitl_resolved',
  'agent_spawned', 'agent_status', 'agent_message', 'agent_completed',
  'answer_delta', 'done', 'error',
])

export async function streamChat(
  sessionId: string,
  body: ChatStreamPayload,
  signal: AbortSignal,
  onEvent: (event: StreamEvent) => void,
) {
  const response = await request(`/sessions/${encodeURIComponent(sessionId)}/chat/stream`, {
    method: 'POST', body, signal, accept: 'text/event-stream',
  })
  if (!response.body || !response.headers.get('content-type')?.includes('text/event-stream')) {
    throw new Error('服务器未返回对话事件流。')
  }

  const reader = response.body
    .pipeThrough(new TextDecoderStream())
    .pipeThrough(new EventSourceParserStream())
    .getReader()
  try {
    while (true) {
      const { value, done } = await reader.read()
      if (done) throw new Error('连接已断开，未收到回答完成事件。')
      if (!value.event || !eventTypes.has(value.event)) continue

      const event = { type: value.event, data: JSON.parse(value.data) } as StreamEvent
      onEvent(event)
      if (event.type === 'error') throw new Error(event.data.message)
      if (event.type === 'done') return
    }
  } finally {
    await reader.cancel()
    reader.releaseLock()
  }
}
