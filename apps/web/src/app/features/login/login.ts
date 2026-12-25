import { HttpErrorResponse } from '@angular/common/http';
import { Component, computed, inject, signal } from '@angular/core';
import { Router, RouterLink } from '@angular/router';

import { AuthService } from '../../core/auth/auth.service';
import { ParticleField } from '../../shared/particle-field/particle-field';
import { problemOf } from '../../core/api/problem';
import { Problem, isMfaChallenge, isMfaSetupChallenge } from '../../core/auth/auth.models';
import { downloadBlob, recoveryPdf, recoveryXls } from '../../shared/recovery-card/recovery-files';
import { QrCode } from '../../shared/qr-code/qr-code';
import { HxCopy } from '../../ui/display';
import { HxField } from '../../ui/forms';
import { HxStepper } from '../../ui/flow';
import { HxError, HxSkeleton } from '../../ui/states';
import { HxCard } from '../../ui/structure';

type Step = 'credentials' | 'install' | 'activate' | 'verify' | 'codes';

export interface AuthenticatorApp {
  readonly name: string;
  readonly note: string;
  readonly ios: string;
  readonly android: string;
}

export const AUTHENTICATOR_APPS: readonly AuthenticatorApp[] = [
  {
    name: 'Google Authenticator',
    note: 'O mais conhecido. Guarda uma cópia na sua conta Google, então trocar de celular não perde o acesso.',
    ios: 'https://apps.apple.com/app/google-authenticator/id388497605',
    android: 'https://play.google.com/store/apps/details?id=com.google.android.apps.authenticator2',
  },
  {
    name: '2FAS',
    note: 'Alternativa de código aberto, com cópia de segurança própria. Escolha um dos dois, não os dois.',
    ios: 'https://apps.apple.com/app/2fas-auth/id1217793794',
    android: 'https://play.google.com/store/apps/details?id=com.twofasapp',
  },
];

@Component({
  selector: 'app-login',
  imports: [HxCard, HxCopy, HxError, HxField, HxSkeleton, HxStepper, ParticleField, QrCode, RouterLink],
  templateUrl: './login.html',
  styleUrl: './login.css',
})
export class Login {
  private readonly auth = inject(AuthService);
  private readonly router = inject(Router);

  readonly apps = AUTHENTICATOR_APPS;

  readonly step = signal<Step>('credentials');
  readonly loading = signal(false);
  readonly error = signal<string | null>(null);
  readonly secret = signal<string | null>(null);
  readonly otpauth = signal<string | null>(null);
  readonly recoveryCodes = signal<string[]>([]);
  readonly celebrating = signal(false);

  readonly email = signal('');
  readonly password = signal('');
  readonly code = signal('');
  readonly savedPdf = signal(false);
  readonly savedXls = signal(false);

  readonly enrolling = computed(() => {
    const step = this.step();
    return step === 'install' || step === 'activate' || (step === 'codes' && this.secret() !== null);
  });

  readonly steps = computed<readonly string[]>(() =>
    this.enrolling()
      ? ['Credenciais', 'Autenticador', 'Códigos de recuperação']
      : this.step() === 'codes'
        ? ['Credenciais', 'Códigos de recuperação']
        : ['Credenciais', 'Segundo fator'],
  );

  readonly stepIndex = computed(() => {
    switch (this.step()) {
      case 'credentials':
        return 0;
      case 'codes':
        return this.enrolling() ? 2 : 1;
      default:
        return 1;
    }
  });

  readonly saved = computed(() => this.savedPdf() || this.savedXls());

  readonly errorTitle = computed(() => {
    switch (this.step()) {
      case 'install':
      case 'activate':
        return 'Não foi possível ativar o autenticador';
      case 'verify':
        return 'Não foi possível confirmar o código';
      case 'codes':
        return 'Não foi possível concluir o acesso';
      default:
        return 'Não foi possível entrar';
    }
  });

  private setupToken: string | null = null;
  private mfaToken: string | null = null;

  submitCredentials(event?: Event): void {
    event?.preventDefault();
    if (this.loading() || !this.email() || !this.password()) {
      return;
    }
    this.start();
    this.auth.login(this.email(), this.password()).subscribe({
      next: (response) => {
        this.loading.set(false);
        if (isMfaSetupChallenge(response)) {
          this.setupToken = response.setup_token;
          this.enroll();
          return;
        }
        if (isMfaChallenge(response)) {
          this.mfaToken = response.mfa_token;
          this.step.set('verify');
          return;
        }
        if (response.recovery_codes?.length) {
          this.recoveryCodes.set(response.recovery_codes);
          this.step.set('codes');
          return;
        }
        this.finish();
      },
      error: (error) => this.fail(error),
    });
  }

  goToActivation(): void {
    this.error.set(null);
    this.step.set('activate');
  }

  backToInstall(): void {
    this.error.set(null);
    this.step.set('install');
  }

  submitCode(event?: Event): void {
    event?.preventDefault();
    if (this.loading() || !this.code()) {
      return;
    }
    this.start();
    const activating = this.step() === 'activate' && this.setupToken;
    const request = activating
      ? this.auth.activateWithSetupToken(this.setupToken ?? '', this.code())
      : this.auth.verifyMfa(this.mfaToken ?? '', this.code());

    request.subscribe({
      next: () => {
        this.loading.set(false);
        if (activating) {
          this.celebrate();
          return;
        }
        this.finish();
      },
      error: (error) => this.fail(error),
    });
  }

  downloadPdf(): void {
    downloadBlob(recoveryPdf(this.email(), this.recoveryCodes()), this.filename('pdf'));
    this.savedPdf.set(true);
  }

  downloadXls(): void {
    downloadBlob(recoveryXls(this.email(), this.recoveryCodes()), this.filename('xls'));
    this.savedXls.set(true);
  }

  continueToApp(): void {
    this.start();
    this.finish();
  }

  private filename(extension: string): string {
    return `hermes-codigos-recuperacao-${new Date().toISOString().slice(0, 10)}.${extension}`;
  }

  private celebrate(): void {
    this.celebrating.set(true);
    setTimeout(() => {
      this.celebrating.set(false);
      this.code.set('');
      this.step.set('codes');
    }, 1200);
  }

  private enroll(): void {
    if (!this.setupToken) {
      return;
    }
    this.loading.set(true);
    this.secret.set(null);
    this.otpauth.set(null);
    this.step.set('install');
    this.auth.enrollWithSetupToken(this.setupToken).subscribe({
      next: (result) => {
        this.loading.set(false);
        this.secret.set(result.secret);
        this.otpauth.set(result.otpauth_url);
        this.recoveryCodes.set(result.recovery_codes);
      },
      error: (error) => {
        this.step.set('credentials');
        this.fail(error);
      },
    });
  }

  private start(): void {
    this.loading.set(true);
    this.error.set(null);
  }

  private finish(): void {
    this.auth.loadPrincipal().subscribe({
      next: () => void this.router.navigate(['/visao-geral']),
      error: () => this.error.set('Não foi possível carregar o perfil.'),
    });
  }

  private fail(error: unknown): void {
    this.loading.set(false);
    const problem = (error as HttpErrorResponse)?.error as Problem | undefined;
    this.error.set(problem?.detail ?? problem?.title ?? problemOf(error).detail);
  }
}
