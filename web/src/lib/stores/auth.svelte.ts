const TOKEN_KEY = 'sovlseek.auth_token';

function readStoredToken(): string {
  try {
    return typeof localStorage !== 'undefined' ? (localStorage.getItem(TOKEN_KEY) ?? '') : '';
  } catch {
    return '';
  }
}

class AuthStore {
  token = $state<string>(readStoredToken());
  required = $state<boolean>(false);

  setToken(next: string): void {
    const trimmed = next.trim();
    this.token = trimmed;
    this.required = false;
    try {
      if (typeof localStorage !== 'undefined') {
        if (trimmed) {
          localStorage.setItem(TOKEN_KEY, trimmed);
        } else {
          localStorage.removeItem(TOKEN_KEY);
        }
      }
    } catch {
      // Ignore storage quota / privacy mode errors.
    }
  }

  clearToken(): void {
    this.setToken('');
  }

  markRequired(): void {
    this.required = true;
  }
}

export const auth = new AuthStore();
