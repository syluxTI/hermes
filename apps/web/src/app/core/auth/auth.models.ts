export interface RoleGrant {
  role_key: string;
  role_name: string;
  requires_mfa: boolean;
  scope_client_id: string | null;
}

export interface Principal {
  user_id: string;
  email: string;
  full_name: string;
  status: string;
  mfa_enabled: boolean;
  roles: RoleGrant[];
  permissions: string[];
  client_ids: string[];
  unrestricted_scope: boolean;
}

export interface TokenResponse {
  access_token: string;
  token_type: string;
  expires_in: number;
  recovery_codes?: string[];
}

export interface MfaChallenge {
  mfa_required: true;
  mfa_token: string;
}

export interface MfaSetupChallenge {
  mfa_setup_required: true;
  setup_token: string;
}

export type LoginResponse = TokenResponse | MfaChallenge | MfaSetupChallenge;

export interface EnrollResponse {
  secret: string;
  otpauth_url: string;
  recovery_codes: string[];
}

export interface Problem {
  type: string;
  title: string;
  status: number;
  detail?: string;
  request_id?: string;
  errors?: { field: string; code: string }[];
}

export function isMfaChallenge(value: LoginResponse): value is MfaChallenge {
  return (value as MfaChallenge).mfa_required === true;
}

export function isMfaSetupChallenge(value: LoginResponse): value is MfaSetupChallenge {
  return (value as MfaSetupChallenge).mfa_setup_required === true;
}
