import { client } from './generated/client.gen';
import { ApiError, formatApiError, isAbortError, unwrapResponse } from './clientHelpers';
import { auth } from '../stores/auth.svelte';

export { ApiError, formatApiError, isAbortError };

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

export async function unwrap<TData, TError>(
  promise: Promise<{ data?: TData; error?: TError; response?: Response }>,
): Promise<TData> {
  return unwrapResponse(promise, () => auth.markRequired());
}
