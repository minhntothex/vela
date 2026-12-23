import { Fragment, useEffect, useState, type ReactNode } from 'react'
import { PreviewArtifact, SaveArtifact } from '../../bindings/github.com/minhntothex/vela/internal/app/executions'
import type { ArtifactPreview, FileSaveResult } from '../../bindings/github.com/minhntothex/vela/internal/app/models'
import type { ArtifactSummary } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { Icon } from '../../components/Icon'
import { useFocusNext } from '../../components/navigation'
import { Button } from '../../components/ui/button'
import { artifactKey, formatBytes } from './liveState'

export interface ArtifactPreviewPanelProps {
  artifacts: ArtifactSummary[]
  selectedKey?: string
  onSelect: (key: string) => void
}

async function copyText(text: string): Promise<boolean> {
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text)
      return true
    }
  } catch {
    // Ignore clipboard unavailability.
  }
  return false
}

// Render inline backtick code spans strictly as React text nodes (no raw HTML).
function renderInline(line: string): ReactNode {
  const parts = line.split(/(`[^`]+`)/g)
  return parts.map((part, index) => {
    if (part.length >= 2 && part.startsWith('`') && part.endsWith('`')) {
      return <code key={index}>{part.slice(1, -1)}</code>
    }
    return <Fragment key={index}>{part}</Fragment>
  })
}

// Safe pure-React Markdown preview without dangerouslySetInnerHTML or raw HTML parsing.
function SafeMarkdown({ content }: { content: string }) {
  const lines = content.replace(/\r\n/g, '\n').split('\n')
  const blocks: ReactNode[] = []
  let i = 0
  while (i < lines.length) {
    const line = lines[i]
    if (line.startsWith('```')) {
      const codeLines: string[] = []
      i++
      while (i < lines.length && !lines[i].startsWith('```')) {
        codeLines.push(lines[i])
        i++
      }
      if (i < lines.length) i++
      blocks.push(<pre key={blocks.length}><code>{codeLines.join('\n')}</code></pre>)
      continue
    }
    const heading = line.match(/^(#{1,6})\s+(.+)$/)
    if (heading) {
      const level = heading[1].length
      const text = renderInline(heading[2])
      const key = blocks.length
      if (level === 1) blocks.push(<h4 key={key} className="em-md-h1">{text}</h4>)
      else if (level === 2) blocks.push(<h5 key={key} className="em-md-h2">{text}</h5>)
      else blocks.push(<h6 key={key} className="em-md-h3">{text}</h6>)
      i++
      continue
    }
    if (/^\s*[-*]\s+/.test(line)) {
      const items: string[] = []
      while (i < lines.length && /^\s*[-*]\s+/.test(lines[i])) {
        items.push(lines[i].replace(/^\s*[-*]\s+/, ''))
        i++
      }
      blocks.push(<ul key={blocks.length} className="em-md-list">
        {items.map((item, idx) => <li key={idx}>{renderInline(item)}</li>)}
      </ul>)
      continue
    }
    if (!line.trim()) {
      i++
      continue
    }
    const para: string[] = []
    while (i < lines.length && lines[i].trim() && !lines[i].startsWith('```') && !/^#{1,6}\s+/.test(lines[i]) && !/^\s*[-*]\s+/.test(lines[i])) {
      para.push(lines[i])
      i++
    }
    blocks.push(<p key={blocks.length}>{renderInline(para.join(' '))}</p>)
  }
  return <div className="em-markdown">{blocks}</div>
}

function formatJsonPreview(content: string): string {
  try {
    return JSON.stringify(JSON.parse(content), null, 2)
  } catch {
    return content
  }
}

export function ArtifactPreviewPanel({ artifacts, selectedKey, onSelect }: ArtifactPreviewPanelProps) {
  const active = (selectedKey ? artifacts.find(item => artifactKey(item) === selectedKey) : undefined) ?? artifacts[0]
  const activeKey = active ? artifactKey(active) : ''
  const [preview, setPreview] = useState<ArtifactPreview | null>(null)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [copiedWhat, setCopiedWhat] = useState('')
  const [saving, setSaving] = useState(false)
  const [saveResult, setSaveResult] = useState<FileSaveResult | null>(null)
  const [saveError, setSaveError] = useState('')
  const focusNext = useFocusNext()

  useEffect(() => {
    setSaveResult(null)
    setSaveError('')
    if (!active) {
      setPreview(null)
      setError('')
      setLoading(false)
      return
    }
    let cancelled = false
    setLoading(true)
    setError('')
    PreviewArtifact({
      runId: active.runId,
      stepId: active.stepId,
      attemptId: active.attemptId,
      name: active.name,
      maxBytes: 262144,
    }).then(
      data => {
        if (cancelled) return
        setPreview(data)
        setLoading(false)
      },
      () => {
        if (cancelled) return
        setPreview(null)
        setError('Artifact preview unavailable or failed integrity verification.')
        setLoading(false)
      },
    )
    return () => { cancelled = true }
  }, [activeKey])

  if (!artifacts.length) {
    return <div className="em-empty" role="status">
      <strong>No artifacts recorded</strong>
      <p>Completed outputs published by this attempt appear here for safe preview.</p>
    </div>
  }

  async function copy(label: string, text: string) {
    const ok = await copyText(text)
    if (ok) {
      setCopiedWhat(label)
      window.setTimeout(() => setCopiedWhat(''), 1800)
    }
  }

  async function handleSave() {
    if (!active) return
    setSaving(true)
    setSaveError('')
    setSaveResult(null)
    try {
      const res = await SaveArtifact({
        runId: active.runId,
        stepId: active.stepId,
        attemptId: active.attemptId,
        name: active.name,
        maxBytes: 1024 * 1024,
      })
      setSaveResult(res)
    } catch {
      setSaveError('Unable to save exported artifact.')
    } finally {
      setSaving(false)
    }
  }

  // The columns follow the width of the inspector, not of the window: the decision column narrows it.
  return <div className="em-artifacts grid min-h-[180px] flex-[1_0_180px] grid-cols-[minmax(160px,220px)_minmax(0,1fr)] gap-3 overflow-hidden @max-[560px]:min-h-[352px] @max-[560px]:grid-cols-1 @max-[560px]:grid-rows-[auto_minmax(180px,1fr)]">
    <ul className="flex flex-col gap-px overflow-auto @max-[560px]:max-h-40" aria-label="Attempt artifacts">
      {artifacts.map(item => {
        const key = artifactKey(item)
        return <li key={key}>
          <button type="button" aria-pressed={key === activeKey} onClick={() => onSelect(key)}
            className="w-full flex-col items-start gap-0.5 rounded px-2.5 py-2 text-left text-xs text-foreground aria-pressed:bg-accent aria-pressed:text-accent-foreground">
            <span className="flex min-w-0 items-center gap-1.5 self-stretch">
              <Icon name="file" size={14} />
              <strong className="min-w-0">{item.filename}</strong>
            </span>
            <small>{item.name} · {formatBytes(item.size)}</small>
          </button>
        </li>
      })}
    </ul>

    <div className="em-artifact-preview flex min-h-0 min-w-0 flex-col overflow-hidden rounded-md border border-border" role="region" aria-label="Artifact preview">
      {active && <div className="em-toolbar">
        <strong>{active.filename}</strong>
        <small>
          {preview?.format ?? active.source} · {formatBytes(active.size)} · {active.sha256.slice(0, 12)}
          {preview?.truncated ? ' · Truncated' : ''}
        </small>
        {preview && !preview.binary && <>
          <Button type="button" variant="outline" onClick={() => copy('content', preview.content)}>
            {copiedWhat === 'content' ? 'Copied' : 'Copy content'}
          </Button>
          <Button type="button" variant="outline" data-export disabled={saving} onClick={handleSave}>
            {saving ? 'Exporting…' : 'Export'}
          </Button>
        </>}
        {preview?.path && <Button type="button" variant="outline" onClick={() => copy('path', preview.path!)}>
          {copiedWhat === 'path' ? 'Path copied' : 'Copy path'}
        </Button>}
      </div>}

      {saveError && <div className="em-inline-error" role="alert">{saveError}</div>}
      {saveResult && <div className="em-export-bar" role="status">
        <span>
          {saveResult.cancelled
            ? 'Artifact export cancelled.'
            : `Saved ${saveResult.filename} (${formatBytes(saveResult.bytes)})`}
        </span>
        <Button type="button" variant="outline" onClick={() => { focusNext('.em-artifact-preview [data-export]'); setSaveResult(null) }}>Dismiss</Button>
      </div>}

      <div className="em-artifact-body scroll flex-1 px-3.5 py-3">
        {loading && <p className="em-log-empty">Loading verified artifact preview…</p>}
        {!loading && error && <div className="em-error" role="alert">{error}</div>}
        {!loading && !error && preview?.binary && <div className="em-inline-note" role="status">
          Binary artifact preview is disabled for safety. Copy the verified path to inspect it externally.
        </div>}
        {!loading && !error && preview && !preview.binary && (
          preview.format === 'markdown'
            ? <SafeMarkdown content={preview.content} />
            : <pre><code>{preview.format === 'json' ? formatJsonPreview(preview.content) : preview.content}</code></pre>
        )}
      </div>
    </div>
  </div>
}
