import { PersistedState } from 'runed';

const TOKEN_KEY = 'sovlseek.auth_token';

class AuthStore {
  private stored = new PersistedState<string>(TOKEN_KEY, '', {
    serializer: {
      serialize: (v) => v,
      deserialize: (v) => v,
    },
  });
  required = $state<boolean>(false);

  get token(): string {
    return this.stored.current;
  }

  setToken(next: string): void {
    this.stored.current = next.trim();
    this.required = false;
  }

  clearToken(): void {
    this.setToken('');
  }

  markRequired(): void {
    this.required = true;
  }
}

export const auth = new AuthStore();
