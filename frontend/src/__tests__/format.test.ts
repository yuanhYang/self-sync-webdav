import { describe, expect, it } from 'vitest';
import { sanitizeReturnTarget } from '../router';
import {
  davHostAndPath,
  expandDavUrl,
  formatAborted,
  formatBytes,
  isValidUsername,
  parseQuotaInput,
  validateOptionalWebPassword,
} from '../utils/format';

describe('format & validation utilities', () => {
  it('formats SI decimal bytes and unloaded null safely', () => {
    expect(formatBytes(null)).toBe('—');
    expect(formatBytes(undefined)).toBe('—');
    expect(formatBytes(0)).toBe('0 B');
    expect(formatBytes(50_000_000)).toBe('50 MB');
    expect(formatBytes(32_000_000)).toBe('32 MB');
    expect(formatBytes(200_000_000_000)).toBe('200 GB');
  });

  it('converts decimal MB/GB quota input to exact integer bytes', () => {
    expect(parseQuotaInput('50', 'MB')).toEqual({ ok: true, bytes: 50_000_000 });
    expect(parseQuotaInput('200', 'GB')).toEqual({ ok: true, bytes: 200_000_000_000 });
    expect(parseQuotaInput('0.5', 'GB')).toEqual({ ok: true, bytes: 500_000_000 });
    expect(parseQuotaInput('0', 'MB').ok).toBe(false);
    expect(parseQuotaInput('-10', 'MB').ok).toBe(false);
    expect(parseQuotaInput('abc', 'MB').ok).toBe(false);
  });

  it('distinguishes three states of aborted (true / false / null)', () => {
    expect(formatAborted(true).label).toBe('已中断');
    expect(formatAborted(false).label).toBe('未中断');
    expect(formatAborted(null).label).toBe('未知');
  });

  it('formats the address for Zotero without a trailing slash', () => {
    expect(expandDavUrl('/dav/alice/', 'https://sync.example')).toBe(
      'https://sync.example/dav/alice',
    );
    expect(expandDavUrl('/dav/alice', 'http://127.0.0.1:5173')).toBe('http://127.0.0.1:5173/dav/alice');
    expect(davHostAndPath('/dav/alice/', 'sync.example')).toBe('sync.example/dav/alice');
  });

  it('validates usernames and UTF-8 web password byte lengths', () => {
    expect(isValidUsername('alice_01-zotero')).toBe(true);
    expect(isValidUsername('Alice')).toBe(false);
    expect(isValidUsername('a/b')).toBe(false);
    expect(isValidUsername('')).toBe(false);

    expect(validateOptionalWebPassword('')).toBeNull();
    expect(validateOptionalWebPassword('short')).not.toBeNull();
    expect(validateOptionalWebPassword('valid-password-123')).toBeNull();
    // 4 Chinese chars = 12 UTF-8 bytes -> valid!
    expect(validateOptionalWebPassword('中文密码')).toBeNull();
  });

  it('sanitizes return targets to known internal routes only', () => {
    expect(sanitizeReturnTarget('/admin/logs?user=alice&failures=1')).toBe(
      '/admin/logs?user=alice&failures=1',
    );
    expect(sanitizeReturnTarget('/me')).toBe('/me');
    expect(sanitizeReturnTarget('//evil.example/me')).toBeNull();
    expect(sanitizeReturnTarget('https://evil.example/me')).toBeNull();
    expect(sanitizeReturnTarget('/login')).toBeNull();
    expect(sanitizeReturnTarget('/unknown')).toBeNull();
  });
});
