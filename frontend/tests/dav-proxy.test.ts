// @vitest-environment node
import { createServer as createHttpServer } from 'node:http';
import { once } from 'node:events';
import type { AddressInfo } from 'node:net';
import { createServer as createViteServer } from 'vite';
import { expect, it, vi } from 'vitest';

it('passes WebDAV OPTIONS challenges and capabilities through the development proxy', async () => {
  const backend = createHttpServer((req, res) => {
    if (req.method !== 'OPTIONS' || req.url !== '/dav/alice/zotero/') {
      res.writeHead(404).end();
    } else if (req.headers.authorization !== 'Basic dGVzdDp0ZXN0') {
      res.writeHead(401, { 'WWW-Authenticate': 'Basic realm="WebDAV"' }).end();
    } else {
      res.writeHead(200, { DAV: '1' }).end();
    }
  });
  backend.listen(0, '127.0.0.1');
  try {
    await once(backend, 'listening');
    const target = 'http://127.0.0.1:' + (backend.address() as AddressInfo).port;
    vi.stubEnv('VITE_BACKEND_ORIGIN', target);
    const vite = await createViteServer({
      cacheDir: 'node_modules/.vite-dav-test',
      server: { middlewareMode: true, hmr: false, watch: null },
      optimizeDeps: { noDiscovery: true, include: [] },
    });
    const proxy = createHttpServer(vite.middlewares);
    try {
      proxy.listen(0, '127.0.0.1');
      await once(proxy, 'listening');
      const port = (proxy.address() as AddressInfo).port;
      const url = 'http://127.0.0.1:' + port + '/dav/alice/zotero/';
      const challenge = await fetch(url, { method: 'OPTIONS' });
      expect(challenge.status).toBe(401);
      expect(challenge.headers.get('WWW-Authenticate')).toBe('Basic realm="WebDAV"');
      const response = await fetch(url, { method: 'OPTIONS', headers: { Authorization: 'Basic dGVzdDp0ZXN0' } });
      expect(response.status).toBe(200);
      expect(response.headers.get('DAV')).toBe('1');
    } finally {
      proxy.close();
      await vite.close();
    }
  } finally {
    vi.unstubAllEnvs();
    backend.close();
  }
});
