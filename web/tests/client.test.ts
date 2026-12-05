import { describe, expect, test } from 'bun:test';
import { ApiError, isAbortError, unwrapResponse } from '../src/lib/api/clientHelpers';

describe('api client helpers', () => {
  test('isAbortError detects DOMException AbortError', () => {
    const abortErr = new DOMException('The operation was aborted.', 'AbortError');
    expect(isAbortError(abortErr)).toBe(true);
    expect(isAbortError(new Error('boom'))).toBe(false);
    expect(isAbortError(null)).toBe(false);
  });

  test('unwrapResponse preserves DOMException AbortError instead of wrapping in ApiError', async () => {
    const abortErr = new DOMException('The operation was aborted.', 'AbortError');
    let caught: unknown;
    try {
      await unwrapResponse(Promise.resolve({ error: abortErr }));
    } catch (err) {
      caught = err;
    }
    expect(caught).toBe(abortErr);
    expect(caught instanceof DOMException).toBe(true);
  });

  test('unwrapResponse wraps non-abort errors in ApiError and triggers 401 callback', async () => {
    let caught: unknown;
    let unauthorizedCalled = false;
    try {
      await unwrapResponse(
        Promise.resolve({
          error: { detail: 'timed out waiting for halofan' },
          response: new Response(null, { status: 401 }),
        }),
        () => {
          unauthorizedCalled = true;
        },
      );
    } catch (err) {
      caught = err;
    }
    expect(unauthorizedCalled).toBe(true);
    expect(caught instanceof ApiError).toBe(true);
    expect((caught as ApiError).status).toBe(401);
    expect((caught as ApiError).message).toBe('timed out waiting for halofan');
  });
});
