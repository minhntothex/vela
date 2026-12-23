// The real screens in a browser, with fixtures in place of the desktop backend.
import { fileURLToPath } from 'node:url'
import { defineConfig, mergeConfig, type Plugin } from 'vite'
import base from '../vite.config.ts'

const file = (path: string) => fileURLToPath(new URL(path, import.meta.url))
const internal = '../src/bindings/github.com/minhntothex/vela/internal/'

// Matched by resolved file, so any way of writing the import is covered.
const swaps = new Map(['app/executions', 'app/management', 'app/runs', 'app/local', 'desktop/service']
  .map(module => [file(internal + module + '.ts'), file(`./fixtures/${module.split('/')[1]}.ts`)]))

const fixtures: Plugin = {
  name: 'preview-fixtures',
  enforce: 'pre',
  async resolveId(source, importer, options) {
    const found = await this.resolve(source, importer, { ...options, skipSelf: true })
    return found && swaps.get(found.id)
  },
  configureServer(server) {
    // The root also holds the desktop index.html, which has no preview case.
    server.middlewares.use((req, res, next) => {
      if (req.url !== '/' && req.url !== '/preview') return next()
      res.writeHead(302, { Location: '/preview/' }).end()
    })
  },
}

export default mergeConfig(base, defineConfig({
  // The frontend directory, so that tools which scan from the root see src.
  root: file('..'),
  cacheDir: 'node_modules/.vite-preview',
  plugins: [fixtures],
  resolve: { alias: [{ find: /^@wailsio\/runtime$/, replacement: file('./fixtures/runtime.ts') }] },
  server: { host: '127.0.0.1', port: 5199, strictPort: true },
}))
