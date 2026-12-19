import { afterEach, expect, it, vi } from 'vitest';
import { api, setAccessToken, setAuthMode } from './client';

afterEach(() => {
  setAccessToken(null);
  setAuthMode('LOCAL');
  vi.unstubAllGlobals();
});

it('shares one refresh between concurrent protected requests and retries them', async () => {
  setAccessToken('expired-token');
  const fetchRequest = vi.fn(async (url: string, request: RequestInit) => {
    if (url === '/api/v1/auth/refresh') {
      return Response.json({ access_token: 'fresh-token' });
    }
    const token = new Headers(request.headers).get('Authorization');
    return token === 'Bearer fresh-token'
      ? Response.json({ ok: true })
      : Response.json({ code: 'UNAUTHORIZED' }, { status: 401 });
  });
  vi.stubGlobal('fetch', fetchRequest);

  await expect(Promise.all([api('/me'), api('/employees')])).resolves.toEqual([{ ok: true }, { ok: true }]);
  expect(fetchRequest.mock.calls.map(([url]) => url)).toEqual([
    '/api/v1/me', '/api/v1/employees', '/api/v1/auth/refresh', '/api/v1/me', '/api/v1/employees',
  ]);
});

it('does not refresh on a rejected login or in corporate mode', async () => {
  const fetchRequest = vi.fn(async () => Response.json({ code: 'UNAUTHORIZED' }, { status: 401 }));
  vi.stubGlobal('fetch', fetchRequest);

  await expect(api('/auth/login', {})).rejects.toThrow('сессия завершена');
  setAuthMode('OIDC');
  await expect(api('/me')).rejects.toThrow('сессия завершена');
  expect(fetchRequest).toHaveBeenCalledTimes(2);
});
