import react from '@vitejs/plugin-react'
import { defineConfig } from 'vitest/config'

export default defineConfig({
  plugins: [react()],
  // The app and its tests import ../build/version.txt?raw, which is outside the package root.
  server: { fs: { allow: ['..'] } },
  test: { environment: 'jsdom' },
})
