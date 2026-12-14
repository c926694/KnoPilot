import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

const proxy = Object.fromEntries(
  ['/api', '/mcp', '/healthz'].map(path => [path, { target: 'http://127.0.0.1:28080' }]),
)

export default defineConfig({
  plugins: [react()],
  server: { port: 28173, strictPort: true, proxy },
  preview: { port: 28173, strictPort: true, proxy },
})
