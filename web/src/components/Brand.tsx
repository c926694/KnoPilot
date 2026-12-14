import { Orbit } from 'lucide-react'
import { Icon } from './ui'

export function Brand({ iconOnly = false }: { iconOnly?: boolean }) {
  return <div className="brand" aria-label={iconOnly ? 'KnoPilot' : undefined}>
    <span className="brand-icon"><Icon icon={Orbit} size={21} /></span>
    {!iconOnly && <span className="brand-name">KnoPilot</span>}
  </div>
}
