import { useEffect, useId, useRef, useState } from 'react'
import type { KeyboardEvent } from 'react'
import { ArrowUpRight, Search } from 'lucide-react'
import type { LucideIcon } from 'lucide-react'
import { Icon, Sheet } from './ui'

export interface CommandItem {
  path: string
  name: string
  icon: LucideIcon
  type: '功能' | '知识库' | '会话'
  description?: string
}

export function CommandPalette({ items, onClose, onSelect }: {
  items: CommandItem[]
  onClose: () => void
  onSelect: (path: string) => void
}) {
  const listId = useId()
  const input = useRef<HTMLInputElement>(null)
  const [query, setQuery] = useState('')
  const [index, setIndex] = useState(0)
  const words = query.trim().toLocaleLowerCase().split(/\s+/)
  const matches = items.filter(item => {
    const text = `${item.name} ${item.description ?? ''} ${item.type}`.toLocaleLowerCase()
    return words.every(word => text.includes(word))
  })
  const activeIndex = Math.min(index, matches.length - 1)

  useEffect(() => input.current?.focus(), [])

  function handleKeys(event: KeyboardEvent<HTMLInputElement>) {
    if (event.nativeEvent.isComposing || matches.length === 0) return
    if (event.key === 'Enter') {
      event.preventDefault()
      onSelect(matches[activeIndex].path)
    }
    if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
      event.preventDefault()
      const next = (activeIndex + (event.key === 'ArrowDown' ? 1 : -1) + matches.length) % matches.length
      setIndex(next)
      document.getElementById(`${listId}-${next}`)?.scrollIntoView({ block: 'nearest' })
    }
  }

  return <Sheet title="快捷搜索" onClose={onClose}>
    <label className="search-field command-search"><Icon icon={Search} />
      <input ref={input} role="combobox" aria-label="搜索会话、知识库或功能" aria-controls={listId} aria-expanded={matches.length > 0}
        aria-activedescendant={activeIndex >= 0 ? `${listId}-${activeIndex}` : undefined}
        value={query} placeholder="搜索会话、知识库或功能…" onKeyDown={handleKeys}
        onChange={event => { setQuery(event.target.value); setIndex(0) }} />
    </label>
    {matches.length === 0 && <p className="command-empty muted" role="status">没有找到匹配项</p>}
    <div className="command-results" id={listId} role="listbox" aria-label="搜索结果">
      {matches.map((item, position) => <button className="command-result" key={item.path} id={`${listId}-${position}`}
        type="button" role="option" aria-selected={position === activeIndex} tabIndex={-1}
        onMouseEnter={() => setIndex(position)} onClick={() => onSelect(item.path)}>
        <Icon icon={item.icon} size={17} /><strong>{item.name}</strong><small>{item.type}</small><Icon icon={ArrowUpRight} size={14} />
      </button>)}
    </div>
  </Sheet>
}
