import { describe, expect, it } from 'vitest';

import { LoginResponse, isMfaChallenge, isMfaSetupChallenge } from './auth.models';

describe('auth.models', () => {
  const tokenResponse: LoginResponse = {
    access_token: 'abc',
    token_type: 'Bearer',
    expires_in: 900,
  };

  const mfaChallenge: LoginResponse = { mfa_required: true, mfa_token: 'mfa' };
  const setupChallenge: LoginResponse = { mfa_setup_required: true, setup_token: 'setup' };

  it('reconhece o desafio de segundo fator', () => {
    expect(isMfaChallenge(mfaChallenge)).toBe(true);
    expect(isMfaChallenge(tokenResponse)).toBe(false);
    expect(isMfaChallenge(setupChallenge)).toBe(false);
  });

  it('reconhece a exigência de matrícula de MFA', () => {
    expect(isMfaSetupChallenge(setupChallenge)).toBe(true);
    expect(isMfaSetupChallenge(tokenResponse)).toBe(false);
    expect(isMfaSetupChallenge(mfaChallenge)).toBe(false);
  });

  it('trata resposta com token como sessão emitida', () => {
    const emitted = !isMfaChallenge(tokenResponse) && !isMfaSetupChallenge(tokenResponse);
    expect(emitted).toBe(true);
  });
});
