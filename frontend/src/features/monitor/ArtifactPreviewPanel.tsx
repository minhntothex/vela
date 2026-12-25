import { Fragment, useCallback, useState, type ReactNode } from 'react'
import { PreviewArtifact, SaveArtifact } from '../../bindings/github.com/minhntothex/vela/internal/app/executions'
import type { FileSaveResult } from '../../bindings/github.com/minhntothex/vela/internal/app/models'
import type { ArtifactSummary } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { Icon } from '../../components/Icon'
import { LoadState, useLoad } from '../../components/LoadState'
import { useFocusNext } from '../../components/navigation'
import { Notice } from '../../components/Notice'
import { Skeleton } from '../../components/Skeleton'
import { Button } from '../../components/ui/button'
import { saveReason } from '../workflows/safeBackendReason'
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
    // Silent: the caller says that the clipboard is unavailable.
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
    // Silent: it is not JSON after all, so it is shown as it is.
    return content
  }
}

export function ArtifactPreviewPanel({ artifacts, selectedKey, onSelect }: ArtifactPreviewPanelProps) {
  const active = (selectedKey ? artifacts.find(item => artifactKey(item) === selectedKey) : undefined) ?? artifacts[0]

  if (!active) {
    return <div className="em-empty" role="status">
      <strong>No artifacts recorded</strong>
      <p>Completed outputs published by this attempt appear here for safe preview.</p>
    </div>
  }

  const activeKey = artifactKey(active)

  // The columns follow the width of the inspector, not of the window: the step list narrows it.
  return <div className="em-artifacts grid min-h-[180px] flex-[1_0_180px] grid-cols-[minmax(160px,220px)_minmax(0,1fr)] gap-3 overflow-hidden @max-[560px]:min-h-[352px] @max-[560px]:grid-cols-1 @max-[560px]:grid-rows-[auto_minmax(180px,1fr)]">
    <ul className="flex flex-col gap-px overflow-auto @max-[560px]:max-h-40" aria-label="Attempt artifacts">
      {artifacts.map(item => {
        const key = artifactKey(item)
        return <li key={key}>
          <button type="button" aria-pressed={key === activeKey} onClick={() => onSelect(key)}
            className="w-full flex-col items-start gap-0.5 rounded px-2.5 py-2 text-left text-xs text-foreground aria-pressed:bg-muted aria-pressed:text-accent-foreground">
            <span className="flex min-w-0 items-center gap-1.5 self-stretch">
              <Icon name="file" size={14} />
              <strong className="min-w-0">{item.filename}</strong>
            </span>
            <small>{item.name} · {formatBytes(item.size)}</small>
          </button>
        </li>
      })}
    </ul>

    {/* A new artifact starts over: nothing of the last one stays on it. */}
    <Preview key={activeKey} artifact={active} />
  </div>
}

function Preview({ artifact }: { artifact: ArtifactSummary }) {
  const { runId, stepId, attemptId, name } = artifact
  const query = useLoad(useCallback(
    () => PreviewArtifact({ runId, stepId, attemptId, name, maxBytes: 262144 }),
    [runId, stepId, attemptId, name],
  ))
  const preview = query.data
  const [copiedWhat, setCopiedWhat] = useState('')
  const [copyFailed, setCopyFailed] = useState(false)
  const [saving, setSaving] = useState(false)
  const [saveResult, setSaveResult] = useState<FileSaveResult | null>(null)
  const [saveError, setSaveError] = useState('')
  const focusNext = useFocusNext()

  async function copy(label: string, text: string) {
    const ok = await copyText(text)
    setCopyFailed(!ok)
    if (ok) {
      setCopiedWhat(label)
      window.setTimeout(() => setCopiedWhat(''), 1800)
    }
  }

  async function handleSave() {
    setSaving(true)
    setSaveError('')
    setSaveResult(null)
    try {
      setSaveResult(await SaveArtifact({ runId, stepId, attemptId, name, maxBytes: 1024 * 1024 }))
    } catch (err) {
      setSaveError(['Unable to save exported artifact.', saveReason(err)].filter(Boolean).join(' '))
    } finally {
      setSaving(false)
    }
  }

  return <div className="em-artifact-preview flex min-h-0 min-w-0 flex-col overflow-hidden border-l border-border @max-[560px]:border-t @max-[560px]:border-l-0" role="region" aria-label="Artifact preview">
    <div className="em-toolbar">
      <strong>{artifact.filename}</strong>
      <small>
        {preview?.format ?? artifact.source} · {formatBytes(artifact.size)} · {artifact.sha256.slice(0, 12)}
        {preview?.truncated ? ' · Truncated' : ''}
      </small>
      {preview && !preview.binary && <>
        <Button type="button" variant="outline" onClick={() => copy('content', preview.content)}>
          {copiedWhat === 'content' ? 'Copied' : 'Copy content'}
        </Button>
        <Button type="button" variant="outline" data-export disabled={saving} aria-busy={saving || undefined} onClick={handleSave}>
          Export
        </Button>
      </>}
      {preview?.path && <Button type="button" variant="outline" onClick={() => copy('path', preview.path!)}>
        {copiedWhat === 'path' ? 'Path copied' : 'Copy path'}
      </Button>}
    </div>

    {saveError && <Notice className="flex-none px-3.5">{saveError}</Notice>}
    {copyFailed && <Notice className="flex-none px-3.5">Clipboard unavailable.</Notice>}
    {saveResult && <div className="em-export-bar" role="status">
      <span>
        {saveResult.cancelled
          ? 'Artifact export cancelled.'
          : `Saved ${saveResult.filename} (${formatBytes(saveResult.bytes)})`}
      </span>
      <Button type="button" variant="outline" onClick={() => { focusNext('.em-artifact-preview [data-export]'); setSaveResult(null) }}>Dismiss</Button>
    </div>}

    {/* It may hold nothing that takes focus, so the keyboard scrolls the area itself. */}
    <div className="em-artifact-body scroll flex-1 px-3.5 py-3" role="region" aria-label="Artifact content" tabIndex={0}>
      <LoadState query={query} name="a verified artifact preview" skeleton={<Skeleton shape="lines" count={6} />}>
        {content => content.binary
          ? <div className="em-inline-note" role="status">
            Binary artifact preview is disabled for safety. Copy the verified path to inspect it externally.
          </div>
          : content.format === 'markdown'
            ? <SafeMarkdown content={content.content} />
            : <pre><code>{content.format === 'json' ? formatJsonPreview(content.content) : content.content}</code></pre>}
      </LoadState>
    </div>
  </div>
}
