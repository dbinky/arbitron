import { defineConfig } from 'vitest/config'
import react from '@vitejs/plugin-react'

export default defineConfig({
  plugins: [react()],
  test: {
    environment: 'jsdom',
    globals: true,
    setupFiles: ['./src/test-setup.ts'],
    // The suite also runs on loaded machines (shared CI runners, mutation
    // testing that runs it many times at once), where a render-heavy test that
    // takes under a second alone has taken over 8s. A hung test still fails.
    testTimeout: 30_000,
    hookTimeout: 30_000,
  },
})
