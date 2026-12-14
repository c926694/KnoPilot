import { createContext, useContext } from 'react'
import type { ReactNode } from 'react'
import { useApi } from '../api/hooks'
import type { KnowledgeBase, Session } from '../api/types'

const WorkspaceResources = createContext<{
  sessions: ReturnType<typeof useApi<Session[]>>
  knowledge: ReturnType<typeof useApi<KnowledgeBase[]>>
} | null>(null)

export function WorkspaceResourcesProvider({ children }: { children: ReactNode }) {
  const sessions = useApi<Session[]>('/sessions')
  const knowledge = useApi<KnowledgeBase[]>('/kbs')

  return <WorkspaceResources.Provider value={{ sessions, knowledge }}>{children}</WorkspaceResources.Provider>
}

export function useWorkspaceResources() {
  const resources = useContext(WorkspaceResources)
  if (!resources) throw new Error('工作区资源尚未初始化。')
  return resources
}
