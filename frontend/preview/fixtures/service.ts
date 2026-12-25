import type { Info as DesktopInfo } from '../../src/bindings/github.com/minhntothex/vela/internal/desktop/models'
import { serve } from '../world'

export const Info = serve((): DesktopInfo => ({ platform: 'darwin', architecture: 'arm64' }))
export const PickWorkspace = serve((): string => '~/code/new-project')
