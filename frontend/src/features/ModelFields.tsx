import { useState } from 'react'
import { Input } from '../components/ui/input'
import { Label } from '../components/ui/label'
import { Select } from '../components/ui/select'

// Refresh from `codex debug models --bundled` (codex 0.179.0) and `claude --help` model aliases.
const knownModels: Record<string, string[]> = {
  codex: ['gpt-6.3-astra', 'gpt-6.2-sol', 'gpt-6.2-astra', 'gpt-6-astra', 'gpt-6.1-sol', 'gpt-6.1-terra',
    'gpt-6-sol', 'gpt-6-luna', 'gpt-5.6-sol', 'gpt-5.6-terra', 'gpt-5.6-luna', 'gpt-5.5'],
  claude: ['fable', 'opus', 'sonnet', 'haiku'],
}

// The model and effort choices of an agent. A form reads them by name; onChange
// reports them to a caller that holds the values itself.
export function ModelFields({ agent, model, effort, onChange }: {
  agent: string
  model: string
  effort: string
  onChange?: (value: { model: string; effort: string }) => void
}) {
  const known = knownModels[agent] ?? []
  const [choice, choose] = useState(!model || known.includes(model) ? model : 'custom')
  return <>
    <Label>Model<Select name={choice === 'custom' ? undefined : 'model'} value={choice} onChange={e => {
      choose(e.target.value)
      onChange?.({ model: e.target.value === 'custom' ? '' : e.target.value, effort })
    }}>
      <option value="">CLI default</option>
      {known.map(id => <option key={id}>{id}</option>)}
      <option value="custom">Custom…</option>
    </Select></Label>
    {agent === 'codex' && <small>Your account may not have access to every listed Codex model.</small>}
    {choice === 'custom' && <Label>Model ID<Input name="model" required defaultValue={known.includes(model) ? '' : model}
      onChange={e => onChange?.({ model: e.target.value, effort })}
      pattern={String.raw`[A-Za-z0-9][A-Za-z0-9._:\/\-]*(\[1m\])?`} title="Enter a model ID or alias without spaces or leading flags." /></Label>}
    <Label>Effort<Select name="effort" defaultValue={effort} onChange={e => onChange?.({ model, effort: e.target.value })}>
      <option value="">CLI default</option>
      {['low', 'medium', 'high', 'xhigh'].map(level => <option key={level}>{level}</option>)}
      {agent === 'claude' && <option>max</option>}
    </Select></Label>
  </>
}
