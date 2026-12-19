import type { ErrorModel } from './generated/types.gen';

export class ApiError extends Error {
  status: number;
  detail: string | undefined;

  constructor(message: string, status: number, detail?: string) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.detail = detail;
  }
}

export function isAbortError(err: unknown): err is Error {
  if (!err || typeof err !== 'object') {
    return false;
  }
  return (err as { name?: unknown }).name === 'AbortError';
}

export function formatApiError(err: unknown, status = 0): string {
  if (err instanceof ApiError) {
    return err.message;
  }
  if (err && typeof err === 'object') {
    const model = err as Partial<ErrorModel>;
    const firstDetail = model.errors?.[0]?.message;
    if (firstDetail) {
      return model.detail ? `${model.detail}: ${firstDetail}` : firstDetail;
    }
    if (model.detail) {
      return model.detail;
    }
    if (model.title) {
      return model.title;
    }
  }
  if (err instanceof Error && err.message) {
    return err.message;
  }
  return status > 0 ? `Request failed (HTTP ${status})` : 'Request failed';
}

export async function unwrapResponse<TData, TError>(
  promise: Promise<{ data?: TData; error?: TError; response?: Response }>,
  onUnauthorized?: () => void,
): Promise<TData> {
  const result = await promise;
  if (result.error !== undefined || result.data === undefined) {
    // Preserve native AbortError so runed resource() ignores superseded/cancelled fetches.
    if (isAbortError(result.error)) {
      throw result.error;
    }
    const status = result.response?.status ?? 0;
    if (status === 401) {
      onUnauthorized?.();
    }
    throw new ApiError(formatApiError(result.error, status), status);
  }
  return result.data;
}
