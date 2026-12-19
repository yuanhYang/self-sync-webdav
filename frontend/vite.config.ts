import { loadEnv } from 'vite';
import { defineConfig } from 'vitest/config';
import react from '@vitejs/plugin-react';
import tailwindcss from '@tailwindcss/vite';

export default defineConfig(({ mode }) => {
  const env = loadEnv(mode, '.', '');
  const backendTarget = env.VITE_BACKEND_ORIGIN || 'http://127.0.0.1:8080';

  return {
    plugins: [react(), tailwindcss()],
    server: {
      port: 5173,
      strictPort: true,
      // The preview uses same-origin requests. Let the DAV backend answer OPTIONS
      // with its authentication challenge and DAV capabilities.
      cors: false,
      proxy: {
        '/api': {
          target: backendTarget,
          changeOrigin: false,
          headers: {
            'X-Forwarded-Proto': 'https',
          },
        },
        '/dav': {
          target: backendTarget,
          changeOrigin: false,
          headers: {
            'X-Forwarded-Proto': 'https',
          },
        },
      },
    },
    build: {
      target: 'es2022',
      sourcemap: false,
      cssCodeSplit: true,
      rollupOptions: {
        output: {
          manualChunks(id) {
            if (id.includes('node_modules/react-dom') || id.includes('node_modules/react/')) {
              return 'vendor-react';
            }
            return undefined;
          },
        },
      },
    },
    test: {
      environment: 'jsdom',
      globals: false,
      setupFiles: ['./src/test/setup.ts'],
    },
  };
});
