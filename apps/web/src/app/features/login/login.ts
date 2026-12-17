import { HttpErrorResponse } from '@angular/common/http';
import { Component, inject, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { Router } from '@angular/router';

import { AuthService } from '../../core/auth/auth.service';
import { Problem, isMfaChallenge, isMfaSetupChallenge } from '../../core/auth/auth.models';

type Step = 'credentials' | 'setup' | 'verify';

@Component({
  selector: 'app-login',
  imports: [FormsModule],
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

  email = '';
  password = '';
  code = '';

  private setupToken: string | null = null;
  private mfaToken: string | null = null;

  submitCredentials(): void {
    this.start();
    this.auth.login(this.email, this.password).subscribe({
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
        this.finish();
      },
      error: (error) => this.fail(error),
    });
  }

  submitCode(): void {
    this.start();
    const request =
      this.step() === 'setup' && this.setupToken
        ? this.auth.activateWithSetupToken(this.setupToken, this.code)
        : this.auth.verifyMfa(this.mfaToken ?? '', this.code);

    request.subscribe({
      next: () => {
        this.loading.set(false);
        this.finish();
      },
      error: (error) => this.fail(error),
    });
  }

  private enroll(): void {
    if (!this.setupToken) {
      return;
    }
    this.loading.set(true);
    this.auth.enrollWithSetupToken(this.setupToken).subscribe({
      next: (result) => {
        this.loading.set(false);
        this.secret.set(result.secret);
        this.recoveryCodes.set(result.recovery_codes);
        this.step.set('setup');
      },
      error: (error) => this.fail(error),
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
    this.error.set(problem?.detail ?? problem?.title ?? 'Falha na comunicação com o servidor.');
  }
}
