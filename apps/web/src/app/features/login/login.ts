import { HttpErrorResponse } from '@angular/common/http';
import { Component, computed, inject, signal } from '@angular/core';
import { Router, RouterLink } from '@angular/router';

import { AuthService } from '../../core/auth/auth.service';
import { ParticleField } from '../../shared/particle-field/particle-field';
import { problemOf } from '../../core/api/problem';
import { Problem, isMfaChallenge, isMfaSetupChallenge } from '../../core/auth/auth.models';
import { drawRecoveryCard } from '../../shared/recovery-card/recovery-card';
import { HxCopy } from '../../ui/display';
import { HxField } from '../../ui/forms';
import { HxStepper } from '../../ui/flow';
import { HxError, HxSkeleton } from '../../ui/states';
import { HxCard } from '../../ui/structure';

type Step = 'credentials' | 'setup' | 'verify' | 'codes';

@Component({
  selector: 'app-login',
  imports: [HxCard, HxCopy, HxError, HxField, HxSkeleton, HxStepper, ParticleField, RouterLink],
  templateUrl: './login.html',
  styleUrl: './login.css',
})
export class Login {
  private readonly auth = inject(AuthService);
  private readonly router = inject(Router);

  readonly step = signal<Step>('credentials');
  readonly loading = signal(false);
  readonly error = signal<string | null>(null);
  readonly secret = signal<string | null>(null);
  readonly recoveryCodes = signal<string[]>([]);

  readonly email = signal('');
  readonly password = signal('');
  readonly code = signal('');
  readonly saved = signal(false);

  readonly steps = computed<readonly string[]>(() =>
    this.step() === 'setup'
      ? ['Credenciais', 'Matrícula do MFA']
      : this.step() === 'codes'
        ? ['Credenciais', 'Códigos de recuperação']
        : ['Credenciais', 'Segundo fator'],
  );

  readonly stepIndex = computed(() => (this.step() === 'credentials' ? 0 : 1));

  readonly errorTitle = computed(() => {
    switch (this.step()) {
      case 'setup':
        return 'Não foi possível ativar o segundo fator';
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

  submitCode(event?: Event): void {
    event?.preventDefault();
    if (this.loading() || !this.code()) {
      return;
    }
    this.start();
    const request =
      this.step() === 'setup' && this.setupToken
        ? this.auth.activateWithSetupToken(this.setupToken, this.code())
        : this.auth.verifyMfa(this.mfaToken ?? '', this.code());

    request.subscribe({
      next: () => {
        this.loading.set(false);
        this.finish();
      },
      error: (error) => this.fail(error),
    });
  }

  downloadCodes(): void {
    const url = drawRecoveryCard(this.email(), this.recoveryCodes());
    const link = document.createElement('a');
    link.href = url;
    link.download = `hermes-codigos-recuperacao-${new Date().toISOString().slice(0, 10)}.png`;
    link.click();
    this.saved.set(true);
  }

  continueToApp(): void {
    this.start();
    this.finish();
  }

  private enroll(): void {
    if (!this.setupToken) {
      return;
    }
    this.loading.set(true);
    this.secret.set(null);
    this.step.set('setup');
    this.auth.enrollWithSetupToken(this.setupToken).subscribe({
      next: (result) => {
        this.loading.set(false);
        this.secret.set(result.secret);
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
