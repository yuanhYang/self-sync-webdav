import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import App from '../App';
import { bumpSessionEpoch } from '../api/client';
import { CodeQuotaBelowUsage, type Me, type SyncLog, type User } from '../types/api';

function jsonEnvelope(status: number, body: unknown, headers?: Record<string, string>): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: {
      'Content-Type': 'application/json',
      ...headers,
    },
  });
}

const adminMe: Me = {
  id: 1,
  username: 'admin',
  role: 'admin',
  quota_bytes: 200_000_000_000,
  used_bytes: 0,
  remaining_bytes: 200_000_000_000,
  has_web_login: true,
  has_dav_password: true,
  sessions: 1,
  dav_url: '/dav/admin/',
};

const aliceMe: Me = {
  id: 2,
  username: 'alice',
  role: 'user',
  quota_bytes: 50_000_000,
  used_bytes: 32_000_000,
  remaining_bytes: 18_000_000,
  has_web_login: true,
  has_dav_password: false,
  sessions: 1,
  dav_url: '/dav/alice/',
};

describe('Phase 2 Frontend Acceptance Flows', () => {
  beforeEach(() => {
    bumpSessionEpoch();
    window.scrollTo = vi.fn();
  });

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  it('shows the personal low-space alert strictly below 5% and clears it when capacity recovers', async () => {
    window.history.replaceState(null, '', '/me');
    const quota = 1000;
    let used = 950;
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      if (String(input) !== '/api/v1/me') return jsonEnvelope(404, { code: 404, message: 'not found', data: null });
      return jsonEnvelope(200, { code: 0, message: 'ok', data: {
        ...aliceMe, quota_bytes: quota, used_bytes: used, remaining_bytes: Math.max(0, quota - used),
      } });
    });
    render(<App />);
    await screen.findByRole('heading', { name: '我的接入' });
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();

    used = 951;
    fireEvent(document, new Event('visibilitychange'));
    expect(await screen.findByRole('alert')).toHaveTextContent('个人存储空间剩余不足 5%，当前可用 49 B');
    for (const [nextUsed, message] of [[1000, '空间已用满'], [1001, '已超过个人配额上限']] as const) {
      used = nextUsed;
      fireEvent.click(screen.getByRole('button', { name: '刷新状态' }));
      await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent(message));
    }
    used = 949;
    fireEvent.click(screen.getByRole('button', { name: '刷新状态' }));
    await waitFor(() => expect(screen.queryByRole('alert')).not.toBeInTheDocument());
  });

  it('refreshes invite requirements automatically and offers retry after failure while preserving the draft', async () => {
    window.history.replaceState(null, '', '/login');
    const requests = new Map<string, unknown>();
    let inviteRequired = true;
    let refreshFails = false;
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = String(input);
      if (init?.body) requests.set(url, JSON.parse(String(init.body)));
      switch (url) {
        case '/api/v1/me':
          return jsonEnvelope(401, { code: 401, message: '请先登录', data: null });
        case '/api/v1/auth/registration':
          if (refreshFails) return jsonEnvelope(503, { code: 503, message: '注册设置暂不可用', data: null });
          return jsonEnvelope(200, { code: 0, message: 'ok', data: { enabled: true, invite_required: inviteRequired } });
        case '/api/v1/auth/registration/code':
          return jsonEnvelope(200, { code: 0, message: 'ok', data: { retry_after_seconds: 60 } });
        case '/api/v1/auth/register':
          return jsonEnvelope(201, { code: 0, message: 'ok', data: null });
        default:
          return jsonEnvelope(404, { code: 404, message: 'not found', data: null });
      }
    });

    const user = userEvent.setup();
    render(<App />);
    await user.click(await screen.findByRole('link', { name: '创建账号' }));
    expect(window.location.pathname).toBe('/register');
    expect(await screen.findByLabelText('邀请码（必填）')).toBeRequired();
    await user.type(screen.getByLabelText('邮箱'), 'alice@example.test');
    await user.type(screen.getByLabelText('用户名'), 'alice');
    await user.type(screen.getByLabelText(/网页密码/), 'alice-web-password');
    expect(screen.getByRole('button', { name: '发送验证码' })).toBeDisabled();
    inviteRequired = false;
    fireEvent.focus(window);
    expect(await screen.findByLabelText('邀请码（选填）')).not.toBeRequired();
    expect(screen.queryByRole('button', { name: /刷新注册设置|重试/ })).not.toBeInTheDocument();
    inviteRequired = true;
    fireEvent(document, new Event('visibilitychange'));
    expect(await screen.findByLabelText('邀请码（必填）')).toBeRequired();
    refreshFails = true;
    fireEvent.focus(window);
    expect(await screen.findByText('注册设置暂不可用')).toBeInTheDocument();
    expect(screen.getByLabelText('邮箱')).toHaveValue('alice@example.test');
    refreshFails = false;
    inviteRequired = false;
    await user.click(screen.getByRole('button', { name: '重试' }));
    expect(await screen.findByLabelText('邀请码（选填）')).not.toBeRequired();
    expect(screen.queryByText('注册设置暂不可用')).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: '重试' })).not.toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: '发送验证码' }));
    expect(await screen.findByText(/验证邮件已提交至 alice@example.test/)).toBeInTheDocument();
    expect(requests.get('/api/v1/auth/registration/code')).toEqual({ email: 'alice@example.test', invite_code: '' });
    await user.type(screen.getByLabelText('邮箱验证码'), '012345');
    await user.type(screen.getByLabelText('确认密码'), 'alice-web-password-wrong');
    await user.click(screen.getByRole('button', { name: '创建账号' }));
    expect(await screen.findByText('两次输入的密码不一致，请重新确认。')).toBeInTheDocument();
    expect(requests.has('/api/v1/auth/register')).toBe(false);
    await user.clear(screen.getByLabelText('确认密码'));
    await user.type(screen.getByLabelText('确认密码'), 'alice-web-password');
    await user.click(screen.getByRole('button', { name: '创建账号' }));
    expect(await screen.findByText('账号已创建，请用用户名和网页密码登录。')).toBeInTheDocument();
    expect(window.location.pathname).toBe('/login');
    expect(requests.get('/api/v1/auth/register')).toEqual({
      email: 'alice@example.test', invite_code: '', code: '012345', username: 'alice', password: 'alice-web-password',
    });
  });

  it('recovers the web password from the login page using the registered email', async () => {
    window.history.replaceState(null, '', '/login');
    const requests = new Map<string, unknown>();
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = String(input);
      if (init?.body) requests.set(url, JSON.parse(String(init.body)));
      if (url === '/api/v1/me') return jsonEnvelope(401, { code: 401, message: '请先登录', data: null });
      if (url === '/api/v1/auth/registration') return jsonEnvelope(200, { code: 0, message: 'ok', data: { enabled: true, invite_required: true } });
      if (url.endsWith('/password-reset/code')) return jsonEnvelope(200, { code: 0, message: 'ok', data: { retry_after_seconds: 60 } });
      if (url.endsWith('/password-reset')) return jsonEnvelope(200, { code: 0, message: 'ok', data: null });
      throw new Error(url);
    });
    const user = userEvent.setup();
    render(<App />);
    await user.click(await screen.findByRole('link', { name: '忘记密码？' }));
    expect(window.location.pathname).toBe('/forgot-password');
    await user.type(await screen.findByLabelText('邮箱'), 'owner@example.test');
    expect(screen.queryByLabelText(/邀请码/)).not.toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: '发送验证码' }));
    expect(await screen.findByText(/如果 owner@example.test 已绑定账号/)).toBeInTheDocument();
    await user.type(screen.getByLabelText('邮箱验证码'), '001234');
    await user.type(screen.getByLabelText(/新密码/), 'new-account-password');
    await user.type(screen.getByLabelText('确认密码'), 'new-account-password');
    await user.click(screen.getByRole('button', { name: '重置密码' }));
    expect(await screen.findByText('网页密码已重置，请用新密码登录。')).toBeInTheDocument();
    expect(window.location.pathname).toBe('/login');
    expect(requests.get('/api/v1/auth/password-reset/code')).toEqual({ email: 'owner@example.test' });
    expect(requests.get('/api/v1/auth/password-reset')).toEqual({ email: 'owner@example.test', code: '001234', password: 'new-account-password' });
  });

  it('lets administrators change the invite requirement and issue and revoke a one-time invite', async () => {
    window.history.replaceState(null, '', '/admin/users');
    let saved: unknown;
    let revoked = false;
    const code = 'example-invite-code';
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = String(input);
      if (url === '/api/v1/me') return jsonEnvelope(200, { code: 0, message: 'ok', data: adminMe });
      if (url === '/api/v1/maintenance') return jsonEnvelope(200, { code: 0, message: 'ok', data: { state: 'active' } });
      if (url === '/api/v1/users') return jsonEnvelope(200, { code: 0, message: 'ok', data: { users: [] } });
      if (url === '/api/v1/admin/registration' && init?.method === 'PATCH') {
        saved = JSON.parse(String(init.body));
        return jsonEnvelope(200, { code: 0, message: 'ok', data: { enabled: true, invite_required: false } });
      }
      if (url === '/api/v1/admin/registration') {
        return jsonEnvelope(200, { code: 0, message: 'ok', data: { enabled: true, invite_required: true, invites: [] } });
      }
      if (url === '/api/v1/admin/registration/invites' && init?.method === 'POST') {
        return jsonEnvelope(201, { code: 0, message: 'ok', data: { id: 1, code, expires_at: '2026-12-07T00:00:00Z' } });
      }
      if (url === '/api/v1/admin/registration/invites/1' && init?.method === 'DELETE') {
        revoked = true;
        return jsonEnvelope(200, { code: 0, message: 'ok', data: null });
      }
      return jsonEnvelope(404, { code: 404, message: 'not found', data: null });
    });

    const user = userEvent.setup();
    render(<App />);
    await user.click(await screen.findByRole('button', { name: '注册设置' }));
    const dialog = within(await screen.findByRole('dialog', { name: '注册设置' }));
    const checkbox = await dialog.findByRole('checkbox', { name: '注册时必须填写邀请码' });
    expect(checkbox).toBeChecked();
    await user.click(checkbox);
    await user.click(dialog.getByRole('button', { name: '保存设置' }));
    expect(await dialog.findByText('注册设置已保存')).toBeInTheDocument();
    expect(saved).toEqual({ invite_required: false });
    await user.click(dialog.getByRole('button', { name: '生成邀请码' }));
    expect(await dialog.findByDisplayValue(code)).toBeInTheDocument();
    await user.click(dialog.getByRole('button', { name: '完成' }));
    expect(dialog.queryByDisplayValue(code)).not.toBeInTheDocument();
    await user.click(dialog.getByRole('button', { name: '撤销邀请码 #1' }));
    expect(await dialog.findByText('邀请码已撤销')).toBeInTheDocument();
    expect(revoked).toBe(true);
  });

  it('enforces identity isolation: admin logs cleared after logout, ordinary user blocked from admin routes & never polls admin endpoints', async () => {
    window.history.replaceState(null, '', '/admin/logs');
    let currentRole: 'admin' | 'user' | null = 'admin';
    const requestedUrls: string[] = [];

    const secretAdminLog: SyncLog = {
      request_id: 'REQ-ADMIN-ONLY-999',
      username: 'secret_researcher',
      method: 'PUT',
      path: '/dav/secret_researcher/zotero/CONFIDENTIAL.zip',
      file_size: 1024,
      status_code: 507,
      aborted: false,
      latency_ms: 12,
      client_ip: '10.0.0.2',
      created_at: '2026-11-29T08:30:09Z',
    };

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = String(input);
      requestedUrls.push(url);

      if (url === '/api/v1/me') {
        if (currentRole === 'admin') {
          return jsonEnvelope(200, { code: 0, message: 'ok', data: adminMe });
        }
        if (currentRole === 'user') {
          return jsonEnvelope(200, { code: 0, message: 'ok', data: aliceMe });
        }
        return jsonEnvelope(401, { code: 401, message: '请先登录', data: null });
      }
      if (url === '/api/v1/maintenance') {
        return jsonEnvelope(200, { code: 0, message: 'ok', data: { state: 'active' } });
      }
      if (url === '/api/v1/users') {
        return jsonEnvelope(200, { code: 0, message: 'ok', data: { users: [] } });
      }
      if (url.startsWith('/api/v1/logs')) {
        return jsonEnvelope(200, {
          code: 0,
          message: 'ok',
          data: { entries: [secretAdminLog], limit: 50, next_before_id: 0 },
        });
      }
      if (url === '/api/v1/auth/logout') {
        currentRole = null;
        return jsonEnvelope(200, { code: 0, message: 'ok', data: null });
      }
      if (url === '/api/v1/auth/login') {
        currentRole = 'user';
        return jsonEnvelope(200, { code: 0, message: 'ok', data: { user_id: 2 } });
      }
      return jsonEnvelope(404, { code: 404, message: 'not found', data: null });
    });

    const user = userEvent.setup();
    render(<App />);

    // 1. Admin sees secret log entry on /admin/logs
    expect((await screen.findAllByText('secret_researcher')).length).toBeGreaterThan(0);

    // 2. Admin logs out
    const logoutButtons = screen.getAllByRole('button', { name: /退出/ });
    await user.click(logoutButtons[0]!);

    expect(await screen.findByRole('heading', { name: '账号登录' })).toBeInTheDocument();
    expect(screen.queryByText('secret_researcher')).not.toBeInTheDocument();

    // 3. Ordinary user alice logs in
    requestedUrls.length = 0;
    await user.type(screen.getByLabelText('用户名'), 'alice');
    await user.type(screen.getByLabelText('网页密码'), 'alice-web-password');
    await user.click(screen.getByRole('button', { name: '登录' }));

    expect(await screen.findByRole('heading', { name: '我的接入' })).toBeInTheDocument();
    expect(screen.queryByText('secret_researcher')).not.toBeInTheDocument();

    // Verify alice NEVER called any admin endpoint (/maintenance, /logs, /users, /stats/overview)
    expect(requestedUrls.some((u) => u.includes('/maintenance'))).toBe(false);
    expect(requestedUrls.some((u) => u.includes('/logs'))).toBe(false);
    expect(requestedUrls.some((u) => u.includes('/users'))).toBe(false);

    // 4. Direct navigation to /admin/logs as ordinary user redirects back to /me with permission notice
    window.history.pushState(null, '', '/admin/logs');
    window.dispatchEvent(new PopStateEvent('popstate'));

    expect(await screen.findByText('该页面需要管理员权限')).toBeInTheDocument();
    expect(window.location.pathname).toBe('/me');
    expect(requestedUrls.some((u) => u.includes('/logs'))).toBe(false);
  });

  it('delivers one-time DAV password in /me and wipes plaintext from DOM after closing modal', async () => {
    window.history.replaceState(null, '', '/me');
    let hasDav = false;

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = String(input);
      if (url === '/api/v1/me') {
        return jsonEnvelope(200, {
          code: 0,
          message: 'ok',
          data: { ...aliceMe, has_dav_password: hasDav },
        });
      }
      if (url === '/api/v1/me/dav-password' && init?.method === 'POST') {
        hasDav = true;
        return jsonEnvelope(200, {
          code: 0,
          message: 'ok',
          data: { dav_password: 'Z7YEGXFT9K4EMQ5R', dav_url: '/dav/alice/' },
        });
      }
      return jsonEnvelope(404, { code: 404, message: 'not found', data: null });
    });

    const user = userEvent.setup();
    render(<App />);

    const issueBtn = await screen.findByRole('button', { name: /签发 WebDAV 专用密码/ });
    await user.click(issueBtn);

    // One-time modal opens with plaintext password
    expect(await screen.findByRole('dialog', { name: 'alice 的 WebDAV 密码' })).toBeInTheDocument();
    expect(screen.getByDisplayValue('Z7YEGXFT9K4EMQ5R')).toBeInTheDocument();

    // Closing modal wipes plaintext and updates status to 已签发
    await user.click(screen.getByRole('button', { name: '我已保存' }));

    await waitFor(() => {
      expect(screen.queryByDisplayValue('Z7YEGXFT9K4EMQ5R')).not.toBeInTheDocument();
    });
    expect(screen.getByText('WebDAV 密码：已签发')).toBeInTheDocument();
  });

  it('handles 50 MB decimal quota creation, 40001 quota-below-usage error, and admin self web-password reset safely', async () => {
    window.history.replaceState(null, '', '/admin/users');

    const bobRow: User = {
      id: 2,
      username: 'bob',
      role: 'user',
      quota_bytes: 50_000_000,
      used_bytes: 30_000_000,
      remaining_bytes: 20_000_000,
      is_active: true,
      has_web_login: false,
      has_dav_password: true,
      sessions: 0,
      created_at: '2026-11-29T08:00:00Z',
      updated_at: '2026-11-29T08:00:00Z',
    };
    const adminRow: User = {
      id: 1,
      username: 'admin',
      role: 'admin',
      quota_bytes: 200_000_000_000,
      used_bytes: 0,
      remaining_bytes: 200_000_000_000,
      is_active: true,
      has_web_login: true,
      has_dav_password: true,
      sessions: 1,
      created_at: '2026-11-29T08:00:00Z',
      updated_at: '2026-11-29T08:00:00Z',
    };

    const capturedPostBodies: unknown[] = [];

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = String(input);
      if (url === '/api/v1/me') {
        return jsonEnvelope(200, { code: 0, message: 'ok', data: adminMe });
      }
      if (url === '/api/v1/maintenance') {
        return jsonEnvelope(200, { code: 0, message: 'ok', data: { state: 'active' } });
      }
      if (url === '/api/v1/stats/overview') {
        return jsonEnvelope(200, {
          code: 0,
          message: 'ok',
          data: {
            total_quota_bytes: 200_000_000_000,
            used_bytes: 30_000_000,
            reserved_bytes: 0,
            remaining_budget_bytes: 199_970_000_000,
            accounts: [],
          },
        });
      }
      if (url === '/api/v1/users' && (!init?.method || init.method === 'GET')) {
        return jsonEnvelope(200, { code: 0, message: 'ok', data: { users: [adminRow, bobRow] } });
      }
      if (url === '/api/v1/users' && init?.method === 'POST') {
        capturedPostBodies.push(JSON.parse(String(init.body)));
        return jsonEnvelope(201, {
          code: 0,
          message: 'ok',
          data: {
            id: 3,
            username: 'carol',
            role: 'user',
            quota_bytes: 50_000_000,
            has_web_login: false,
          },
        });
      }
      if (url === '/api/v1/users/2' && init?.method === 'PATCH') {
        return jsonEnvelope(409, {
          code: CodeQuotaBelowUsage,
          message: '配额不能小于当前已用空间',
          data: null,
        });
      }
      if (url === '/api/v1/users/1/reset-web-password' && init?.method === 'POST') {
        return jsonEnvelope(200, {
          code: 0,
          message: 'ok',
          data: { id: 1, sessions_cleared: true, web_password: 'NEW-ADMIN-SECRET' },
        });
      }
      return jsonEnvelope(404, { code: 404, message: 'not found', data: null });
    });

    const user = userEvent.setup();
    render(<App />);

    // Wait for Users table
    expect((await screen.findAllByText('bob')).length).toBeGreaterThan(0);

    // 1. Create 50 MB user -> verifies exact JSON `"quota_bytes": 50000000`
    const createBtns = screen.getAllByRole('button', { name: '新建账号' });
    await user.click(createBtns[0]!);

    const createDialog = await screen.findByRole('dialog', { name: '新建账号' });
    await user.type(within(createDialog).getByLabelText('用户名'), 'carol');
    const quotaInput = within(createDialog).getByLabelText(/个人配额/);
    const quotaUnit = within(createDialog).getByLabelText('新建账号配额单位');
    expect(quotaInput).toHaveValue('2');
    expect(quotaUnit).toHaveValue('GB');
    await user.selectOptions(quotaUnit, 'MB');
    await user.clear(quotaInput);
    await user.type(quotaInput, '50');
    await user.click(within(createDialog).getByRole('button', { name: '创建账号' }));

    await waitFor(() => {
      expect(capturedPostBodies).toContainEqual({
        username: 'carol',
        role: 'user',
        quota_bytes: 50_000_000,
        web_password: '',
      });
    });

    // 2. Edit bob's quota below usage -> 40001 keeps draft input and shows field error
    const editButtons = screen.getAllByRole('button', { name: '修改配额' });
    // Second row in sorted [admin, bob] is bob
    await user.click(editButtons[1]!);

    const editDialog = await screen.findByRole('dialog', { name: /修改配额 · bob/ });
    const editInput = within(editDialog).getByLabelText(/新个人配额/);
    await user.clear(editInput);
    await user.type(editInput, '10');
    await user.click(within(editDialog).getByRole('button', { name: '保存更改' }));

    expect(await within(editDialog).findByText('配额不能小于当前已用空间')).toBeInTheDocument();
    expect(editInput).toHaveValue('10'); // Draft value preserved!
    await user.click(within(editDialog).getByRole('button', { name: '取消' }));

    // 3. Admin resets own web password -> allows saving generated password BEFORE redirecting to /login!
    await user.click(screen.getByRole('button', { name: '更多操作 · admin' }));
    await user.click(screen.getByRole('menuitem', { name: '网页密码' })); // admin row

    const resetDialog = await screen.findByRole('dialog', { name: /重置网页登录密码 · admin/ });
    await user.click(within(resetDialog).getByRole('button', { name: '确认重置网页密码' }));

    // Admin MUST see the generated password modal first, not get kicked to /login prematurely!
    expect(
      await screen.findByRole('dialog', { name: 'admin 的网页登录密码' }),
    ).toBeInTheDocument();
    expect(screen.getByDisplayValue('NEW-ADMIN-SECRET')).toBeInTheDocument();

    // Clicking acknowledge now takes admin to /login
    await user.click(screen.getByRole('button', { name: '我已保存，前往重新登录' }));
    expect(await screen.findByRole('heading', { name: '账号登录' })).toBeInTheDocument();
  });

  it('renders 3-state aborted logs, cursor pagination, and row details with account jump link', async () => {
    window.history.replaceState(null, '', '/admin/logs');

    const page1: SyncLog[] = [
      {
        request_id: 'REQ-PAGE1-A',
        username: 'alice',
        method: 'PUT',
        path: '/dav/alice/zotero/ITEM1111.zip',
        file_size: 0,
        status_code: 507,
        aborted: true,
        latency_ms: 21,
        client_ip: '127.0.0.1',
        created_at: '2026-11-29T10:00:00Z',
      },
      {
        request_id: 'REQ-PAGE1-B',
        username: 'alice',
        method: 'GET',
        path: '/dav/alice/zotero/OLD00000.zip',
        file_size: 2048,
        status_code: 200,
        aborted: null, // Legacy null state!
        latency_ms: 8,
        client_ip: '127.0.0.1',
        created_at: '2026-11-29T09:50:00Z',
      },
    ];

    const page2: SyncLog[] = [
      {
        request_id: 'REQ-PAGE2-C',
        username: 'bob',
        method: 'PUT',
        path: '/dav/bob/zotero/ITEM2222.zip',
        file_size: 4096,
        status_code: 201,
        aborted: false,
        latency_ms: 15,
        client_ip: '127.0.0.1',
        created_at: '2026-11-29T09:00:00Z',
      },
    ];

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = String(input);
      if (url === '/api/v1/me') {
        return jsonEnvelope(200, { code: 0, message: 'ok', data: adminMe });
      }
      if (url === '/api/v1/maintenance') {
        return jsonEnvelope(200, { code: 0, message: 'ok', data: { state: 'active' } });
      }
      if (url === '/api/v1/users') {
        return jsonEnvelope(200, { code: 0, message: 'ok', data: { users: [] } });
      }
      if (url.includes('before_id=42')) {
        return jsonEnvelope(200, {
          code: 0,
          message: 'ok',
          data: { entries: page2, limit: 50, next_before_id: 0 },
        });
      }
      if (url.startsWith('/api/v1/logs')) {
        return jsonEnvelope(200, {
          code: 0,
          message: 'ok',
          data: { entries: page1, limit: 50, next_before_id: 42 },
        });
      }
      return jsonEnvelope(404, { code: 404, message: 'not found', data: null });
    });

    const user = userEvent.setup();
    render(<App />);

    // Verify three-state aborted badges & cursor pagination button
    expect((await screen.findAllByText('507 空间不足')).length).toBeGreaterThan(0);
    expect(screen.getByText('已中断')).toBeInTheDocument();
    expect(screen.getByText('未知')).toBeInTheDocument();

    const loadMoreBtn = screen.getByRole('button', { name: '加载更多' });
    await user.click(loadMoreBtn);

    expect((await screen.findAllByText('/dav/bob/zotero/ITEM2222.zip')).length).toBeGreaterThan(0);
    expect(screen.getByText('未中断')).toBeInTheDocument();
    expect(screen.getByText('已加载全部记录')).toBeInTheDocument();

    // Open row detail and verify request_id, full path, and account jump link
    const detailBtns = screen.getAllByRole('button', { name: '查看请求 REQ-PAGE1-A 详情' });
    await user.click(detailBtns[0]!);

    const detailModal = await screen.findByRole('dialog', { name: '同步请求详情' });
    expect(within(detailModal).getByText('REQ-PAGE1-A')).toBeInTheDocument();
    const viewAccountLink = within(detailModal).getByRole('link', { name: '查看账号（alice）' });
    expect(viewAccountLink).toHaveAttribute('href', '/admin/users?q=alice');
  });

  it('disables login submit during 429 Retry-After countdown and executes Ops backup cleanly', async () => {
    window.history.replaceState(null, '', '/login');
    let loggedIn = false;

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = String(input);
      if (url === '/api/v1/me') {
        if (!loggedIn) {
          return jsonEnvelope(401, { code: 401, message: '请先登录', data: null });
        }
        return jsonEnvelope(200, { code: 0, message: 'ok', data: adminMe });
      }
      if (url === '/api/v1/auth/login' && init?.method === 'POST') {
        if (!loggedIn) {
          loggedIn = true;
          return jsonEnvelope(
            429,
            { code: 429, message: '登录请求过多，请稍后重试', data: null },
            { 'Retry-After': '12' },
          );
        }
        return jsonEnvelope(200, { code: 0, message: 'ok', data: { user_id: 1 } });
      }
      if (url === '/api/v1/maintenance') {
        return jsonEnvelope(200, { code: 0, message: 'ok', data: { state: 'active' } });
      }
      if (url === '/api/v1/backup' && init?.method === 'POST') {
        return jsonEnvelope(200, {
          code: 0,
          message: 'ok',
          data: {
            database_path: '/backup/2026-11-30/database.sqlite',
            manifest_path: '/backup/2026-11-30/manifest.sha256.json',
            attachment_bytes: 50_000_000,
            attachment_files: 3,
            duration_ms: 210,
            writes_paused_ms: 140,
          },
        });
      }
      return jsonEnvelope(404, { code: 404, message: 'not found', data: null });
    });

    const user = userEvent.setup();
    render(<App />);

    await user.type(await screen.findByLabelText('用户名'), 'admin');
    await user.type(screen.getByLabelText('网页密码'), 'admin-secret-password');
    await user.click(screen.getByRole('button', { name: '登录' }));

    expect(await screen.findByText('登录请求过多，请稍后重试')).toBeInTheDocument();
    const coolingBtn = screen.getByRole('button', { name: /请等待 \d+ 秒后重试/ });
    expect(coolingBtn).toBeDisabled();

    // Now test Ops page directly in a fresh mount as logged-in admin
    cleanup();
    window.history.replaceState(null, '', '/admin/ops');
    render(<App />);

    const destInput = await screen.findByLabelText(/目标绝对路径/);
    await user.type(destInput, '/backup/2026-11-30');
    await user.click(screen.getByRole('checkbox', { name: /同时复制附件/ }));
    await user.click(screen.getByRole('button', { name: '创建备份' }));

    const confirmDialog = await screen.findByRole('dialog', { name: '确认创建一致性热备份' });
    await user.click(within(confirmDialog).getByRole('button', { name: '开始热备份' }));

    expect(await screen.findByText('/backup/2026-11-30/database.sqlite')).toBeInTheDocument();
    expect(screen.getByText('/backup/2026-11-30/manifest.sha256.json')).toBeInTheDocument();
    expect(screen.getByText('50 MB')).toBeInTheDocument();
  });
});
