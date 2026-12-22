import type { ReactNode } from 'react'
import type { ApprovalBypass, ConditionTest } from '../../bindings/github.com/minhntothex/vela/internal/app/models'
import './conditionNotes.css'

// References and tests only: a compared value is never shown.
export function describeTests(tests?: ConditionTest[] | null): string {
  return (tests ?? []).map(item => `${item.ref} (test: ${item.test})`).join(', ')
}

export function BypassWarning({ bypasses, children }: { bypasses?: ApprovalBypass[] | null; children?: ReactNode }) {
  if (!bypasses?.length) return null
  return <div className="bypass-warning" role="group" aria-label="Approval bypass warning">
    <strong>Warning: approval can be bypassed</strong>
    <ul>
      {bypasses.map(item => <li key={item.gateId}>
        Approval {item.gateId} {item.certain ? 'will not be asked' : 'may not be asked'} before step {item.targetId}.
        {' '}Depends on {describeTests(item.tests)}.
      </li>)}
    </ul>
    <div>A target step may still be skipped by its own condition.</div>
    {children}
  </div>
}
