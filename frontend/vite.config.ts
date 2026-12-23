import { fileURLToPath } from 'node:url'
import tailwindcss from '@tailwindcss/vite'
import react from '@vitejs/plugin-react'
import { defineConfig } from 'vitest/config'

export default defineConfig({
  plugins: [react(), tailwindcss()],
  resolve: { alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) } },
  // The app and its tests import ../build/version.txt?raw, which is outside the package root.
  server: { fs: { allow: ['..'] } },
  // The default 5 s is too short on a busy machine: in the full run the slowest
  // tests take 2-3 s when it is free and about 7 s at a load of twice its cores.
  test: { environment: 'jsdom', testTimeout: 20_000 },
})
