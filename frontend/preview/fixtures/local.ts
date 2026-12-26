import type { CleanupPreview, Detection, ServerList } from '../../src/bindings/github.com/minhntothex/vela/internal/app/models'
import type { Usage } from '../../src/bindings/github.com/minhntothex/vela/internal/storage/models'
import { serve, world } from '../world'

export const SetTheme = serve((theme: string): void => { world.settings.theme = theme })

export const StorageUsage = serve((): Usage => ({ databaseBytes: 1_048_576, artifactBytes: 24_576, artifactCount: 6 }))
export const PreviewCleanup = serve((): CleanupPreview =>
  ({ token: 'cleanup', retentionDays: world.settings.retentionDays, versions: 3, bytes: 12_288 }))
export const ConfirmCleanup = serve((_token: string, _confirmed: boolean): void => {})

export const MCPServerNames = serve((agent: string, _executable: string): ServerList =>
  agent === 'codex' ? { names: ['docs', 'search'], unreadable: [] } : { names: ['browser', 'tickets'], unreadable: ['beacon'] })

// Operator's check fails and Scout is signed out, so the list shows every kind of line.
export const DetectProfile = serve((id: string): Detection => {
  const profile = world.profiles.find(item => item.id === id)!
  if (id === 'operator') throw new Error('Enter an absolute executable path or leave it blank to search PATH.')
  if (profile.agent === 'agy') {
    return {
      profileIds: [id], path: profile.executable || '/usr/local/bin/agy',
      version: '1.6.4', authentication: 'Unknown',
      interrupt: 'Available', permissions: 'Available', questions: 'Available',
    }
  }
  const codex = profile.agent === 'codex'
  return {
    profileIds: [id], path: profile.executable || `/usr/local/bin/${profile.agent}`,
    version: codex ? '0.179.0' : '2.1.346', authentication: codex ? 'Unknown' : id === 'scout' ? 'Unavailable' : 'Available',
    interrupt: 'Available', permissions: codex ? 'Unavailable' : 'Unknown', questions: 'Unknown',
  }
})
