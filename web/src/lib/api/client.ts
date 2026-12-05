import { client } from './generated/client.gen';
import type { ErrorModel } from './generated/types.gen';
import { auth } from '../stores/auth.svelte';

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

let initialized = false;

export function initApiClient(): void {
  if (initialized) {
    return;
  }
  initialized = true;

  client.setConfig({
    baseUrl: '',
  });

  client.interceptors.request.use((request) => {
    const tok = auth.token;
    if (tok && !request.headers.has('Authorization')) {
      request.headers.set('Authorization', `Bearer ${tok}`);
    }
    return request;
  });

  client.interceptors.response.use((response) => {
    if (response.status === 401) {
      auth.markRequired();
    }
    return response;
  });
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

export async function unwrap<TData, TError>(
  promise: Promise<{ data?: TData; error?: TError; response?: Response }>,
): Promise<TData> {
  const result = await promise;
  if (result.error !== undefined || result.data === undefined) {
    const status = result.response?.status ?? 0;
    if (status === 401) {
      auth.markRequired();
    }
    throw new ApiError(formatApiError(result.error, status), status);
  }
  return result.data;
}
