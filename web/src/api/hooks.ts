import { useCallback, useEffect, useState } from 'react'
import { api, ApiError, errorMessage } from './client'

interface Resource<T> {
  path: string
  data?: T
  error?: string
  status?: number
}

export function useApi<T>(path: string | null, pollingInterval?: number) {
  const [resource, setResource] = useState<Resource<T>>()
  const [revision, setRevision] = useState(0)
  const refresh = useCallback(() => setRevision(value => value + 1), [])

  useEffect(() => {
    if (!path) return
    const controller = new AbortController()
    let timeout: number | undefined

    async function load() {
      try {
        const data = await api<T>(path!, { signal: controller.signal })
        if (!controller.signal.aborted) setResource({ path: path!, data })
      } catch (error) {
        if (!controller.signal.aborted) setResource({ path: path!, error: errorMessage(error), status: error instanceof ApiError ? error.status : undefined })
      } finally {
        if (pollingInterval && !controller.signal.aborted) {
          timeout = window.setTimeout(load, pollingInterval)
        }
      }
    }

    void load()
    return () => {
      controller.abort()
      window.clearTimeout(timeout)
    }
  }, [path, revision, pollingInterval])

  const current = resource?.path === path ? resource : undefined
  return {
    data: current?.data,
    error: current?.error,
    status: current?.status,
    loading: Boolean(path && !current),
    refresh,
  }
}

export function useAction() {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  async function run(action: () => Promise<void>) {
    setBusy(true)
    setError('')
    try {
      await action()
    } catch (failure) {
      setError(errorMessage(failure))
    } finally {
      setBusy(false)
    }
  }
  return { busy, error, run, clearError: () => setError('') }
}
