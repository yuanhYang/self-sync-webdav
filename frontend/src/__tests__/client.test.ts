import { afterEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError, bumpSessionEpoch, isStaleSessionError } from '../api/client';
import { CodeQuotaBelowUsage } from '../types/api';

describe('API client envelope, headers, and session epoch', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('treats HTTP 201 + code 0 as success and HTTP 200 + data null on logout as success', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = String(input);
      if (url === '/api/v1/users') {
        return new Response(
          JSON.stringify({
            code: 0,
            message: 'ok',
            data: {
              id: 2,
              username: 'alice',
              role: 'user',
              quota_bytes: 50_000_000,
              has_web_login: false,
            },
          }),
          { status: 201, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response(JSON.stringify({ code: 0, message: 'ok', data: null }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    });

    const created = await api.createUser({
      username: 'alice',
      role: 'user',
      quota_bytes: 50_000_000,
      web_password: '',
    });
    expect(created.status).toBe(201);
    expect(created.user.quota_bytes).toBe(50_000_000);

    const loggedOut = await api.logout();
    expect(loggedOut).toBeNull();
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });

  it('surfaces business code 40001 on HTTP 409 and Retry-After on HTTP 429', async () => {
    vi.spyOn(globalThis, 'fetch')
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            code: CodeQuotaBelowUsage,
            message: '配额不能小于当前已用空间',
            data: null,
          }),
          { status: 409, headers: { 'Content-Type': 'application/json' } },
        ),
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            code: 429,
            message: '登录请求过多，请稍后重试',
            data: null,
          }),
          {
            status: 429,
            headers: { 'Content-Type': 'application/json', 'Retry-After': '15' },
          },
        ),
      );

    await expect(api.patchUser(2, { quota_bytes: 1000 })).rejects.toMatchObject({
      status: 409,
      code: CodeQuotaBelowUsage,
      message: '配额不能小于当前已用空间',
    });

    await expect(api.login({ username: 'admin', password: 'pw' })).rejects.toMatchObject({
      status: 429,
      retryAfterSeconds: 15,
    });
  });

  it('handles non-JSON HTML gateway responses without crashing', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
      new Response('<html><body>502 Bad Gateway</body></html>', {
        status: 502,
        headers: { 'Content-Type': 'text/html' },
      }),
    );

    try {
      await api.overview();
      expect.unreachable('should throw');
    } catch (err) {
      expect(err).toBeInstanceOf(ApiError);
      const apiErr = err as ApiError;
      expect(apiErr.status).toBe(502);
      expect(apiErr.isGatewayNonJson).toBe(true);
    }
  });

  it('sends DELETE with JSON body when purging disabled account attachments', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
      new Response(
        JSON.stringify({
          code: 0,
          message: 'ok',
          data: { id: 3, username: 'bob', released_bytes: 1048576, attachments_left: 0 },
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      ),
    );

    const res = await api.purgeUserAttachments(3, { confirm: 'bob' });
    expect(res.released_bytes).toBe(1048576);
    expect(fetchSpy).toHaveBeenCalledWith(
      '/api/v1/users/3/attachments',
      expect.objectContaining({
        method: 'DELETE',
        body: JSON.stringify({ confirm: 'bob' }),
      }),
    );
  });

  it('rejects stale responses when session epoch advances mid-request', async () => {
    let resolveFetch!: (res: Response) => void;
    vi.spyOn(globalThis, 'fetch').mockImplementationOnce(
      () =>
        new Promise<Response>((resolve) => {
          resolveFetch = resolve;
        }),
    );

    const pending = api.overview();
    bumpSessionEpoch();
    resolveFetch(
      new Response(
        JSON.stringify({
          code: 0,
          message: 'ok',
          data: {
            total_quota_bytes: 100,
            used_bytes: 0,
            reserved_bytes: 0,
            remaining_budget_bytes: 100,
            accounts: [],
          },
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      ),
    );

    await expect(pending).rejects.toSatisfy((err: unknown) => isStaleSessionError(err));
  });
});
