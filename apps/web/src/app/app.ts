import { Component, inject, signal } from '@angular/core';
import { RouterLink, RouterLinkActive, RouterOutlet } from '@angular/router';

import { AuthService } from './core/auth/auth.service';

@Component({
  imports: [RouterOutlet, RouterLink, RouterLinkActive],
  selector: 'app-root',
  styleUrl: './app.css',
  templateUrl: './app.html',
})
export class App {
  private readonly auth = inject(AuthService);

  readonly principal = this.auth.principal;
  readonly isAuthenticated = this.auth.isAuthenticated;
  readonly theme = signal<'paper' | 'ink'>('paper');

  toggleTheme(): void {
    const next = this.theme() === 'paper' ? 'ink' : 'paper';
    this.theme.set(next);
    if (next === 'ink') {
      document.documentElement.setAttribute('data-theme', 'ink');
    } else {
      document.documentElement.removeAttribute('data-theme');
    }
  }

  logout(): void {
    this.auth.logout();
  }
}
