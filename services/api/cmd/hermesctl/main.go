package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/platform/crypto"
	"github.com/sylux/hermes/services/api/internal/platform/migrate"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), rotationAwareTimeout())
	defer cancel()

	var err error
	switch os.Args[1] {
	case "migrate":
		err = runMigrate(ctx, os.Args[2:])
	case "create-user":
		err = runCreateUser(ctx, os.Args[2:])
	case "reset-password":
		err = runResetPassword(ctx, os.Args[2:])
	case "unlock-user":
		err = runUnlockUser(ctx, os.Args[2:])
	case "disable-mfa":
		err = runDisableMFA(ctx, os.Args[2:])
	case "set-app-password":
		err = runSetAppPassword(ctx, os.Args[2:])
	case "rotate-encryption-key":
		err = runRotateKey(ctx, os.Args[2:])
	case "copy-storage":
		err = runCopyStorage(ctx, os.Args[2:])
	case "mail-preview":
		err = runMailPreview(ctx, os.Args[2:])
	case "mail-test":
		err = runMailTest(ctx, os.Args[2:])
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "erro:", err)
		os.Exit(1)
	}
}

func rotationAwareTimeout() time.Duration {
	if len(os.Args) > 1 && (os.Args[1] == "rotate-encryption-key" || os.Args[1] == "copy-storage") {
		return 2 * time.Hour
	}
	return 2 * time.Minute
}

func usage() {
	fmt.Fprintln(os.Stderr, `hermesctl

  migrate up [-dir db/migrations] [-url $HERMES_MIGRATION_URL]
  migrate down -steps N [-dir ...] [-url ...]
  migrate status [-dir ...] [-url ...]
  create-user -email x@y.z -name "Nome" -password "..." [-role owner] [-url ...]
  reset-password -email x@y.z -password "..." [-url ...]
  unlock-user -email x@y.z [-url ...]
  disable-mfa -email x@y.z [-url ...]
  set-app-password -password "..." [-role hermes_app] [-url ...]
  rotate-encryption-key [-from N] [-to N] [-batch 200] [-actor "nome"] [-dry-run] [-url ...]
      Recifra todo segredo guardado com a chave anterior para a chave vigente.
      Exige HERMES_ENCRYPTION_KEY (nova) e HERMES_ENCRYPTION_KEY_PREVIOUS (antiga).
  copy-storage [-from volume] [-to bucket] [-realm all] [-root ...] [-workers 4]
               [-dry-run] [-verify] [-compare] [-limit N] [-max-mb N]
      Copia o acervo de originais entre o volume e o bucket, endereco por endereco,
      conferindo cada objeto antes e depois. Nunca remove nada da origem.
  mail-preview [-out tmp/mail-preview] [-base-url https://hermes.sylux.com.br] [-only termo]
      Escreve em disco o HTML de cada corpo de e-mail do catalogo, com dados de exemplo,
      para revisao visual. Nao envia nada e nao toca no banco.
  mail-test -to x@y.z [-name "Nome"] [-template account.welcome] [-base-url ...]
      Envia um e-mail real pelo Brevo usando HERMES_BREVO_API_KEY do ambiente, para
      provar credencial e entrega. Nao grava em email_messages.`)
}

func adminURL(flagValue string) (string, error) {
	if strings.TrimSpace(flagValue) != "" {
		return flagValue, nil
	}
	if v := os.Getenv("HERMES_MIGRATION_URL"); v != "" {
		return v, nil
	}
	if v := os.Getenv("HERMES_DATABASE_URL"); v != "" {
		return v, nil
	}
	return "", errors.New("informe -url ou defina HERMES_MIGRATION_URL")
}

func connect(ctx context.Context, url string) (*pgx.Conn, error) {
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("conexão falhou: %w", err)
	}
	return conn, nil
}

func runMigrate(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("use migrate up, migrate down ou migrate status")
	}
	fs := flag.NewFlagSet("migrate", flag.ExitOnError)
	dir := fs.String("dir", "db/migrations", "diretório das migrações")
	url := fs.String("url", "", "url de conexão administrativa")
	steps := fs.Int("steps", 1, "quantidade de migrações a reverter")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	connURL, err := adminURL(*url)
	if err != nil {
		return err
	}
	conn, err := connect(ctx, connURL)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(ctx) }()

	switch args[0] {
	case "up":
		applied, err := migrate.Up(ctx, conn, *dir)
		if err != nil {
			return err
		}
		if len(applied) == 0 {
			fmt.Println("nenhuma migração pendente")
			return nil
		}
		for _, name := range applied {
			fmt.Println("aplicada:", name)
		}
		return nil
	case "down":
		reverted, err := migrate.Down(ctx, conn, *dir, *steps)
		if err != nil {
			return err
		}
		for _, name := range reverted {
			fmt.Println("revertida:", name)
		}
		return nil
	case "status":
		if err := migrate.EnsureTable(ctx, conn); err != nil {
			return err
		}
		applied, err := migrate.Applied(ctx, conn)
		if err != nil {
			return err
		}
		all, err := migrate.Load(*dir)
		if err != nil {
			return err
		}
		for _, m := range all {
			state := "pendente"
			if checksum, ok := applied[m.Version]; ok {
				state = "aplicada"
				if !m.Matches(checksum) {
					state = "ALTERADA APOS APLICADA"
				}
			}
			fmt.Printf("%s_%s: %s\n", m.Version, m.Name, state)
		}
		return nil
	default:
		return errors.New("subcomando inválido de migrate")
	}
}

func runCreateUser(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("create-user", flag.ExitOnError)
	email := fs.String("email", "", "e-mail")
	name := fs.String("name", "", "nome completo")
	password := fs.String("password", "", "senha")
	role := fs.String("role", "owner", "papel inicial")
	url := fs.String("url", "", "url de conexão")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *email == "" || *name == "" || *password == "" {
		return errors.New("-email, -name e -password são obrigatórios")
	}
	if len(*password) < 12 {
		return errors.New("a senha deve ter ao menos 12 caracteres")
	}
	connURL, err := adminURL(*url)
	if err != nil {
		return err
	}
	conn, err := connect(ctx, connURL)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(ctx) }()

	hash, err := crypto.HashPassword(*password)
	if err != nil {
		return err
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var userID string
	err = tx.QueryRow(ctx, `
		INSERT INTO users (email, full_name, password_hash, status)
		VALUES ($1, $2, $3, 'active')
		ON CONFLICT DO NOTHING
		RETURNING id`, *email, *name, hash).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("usuário %s já existe", *email)
	}
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `
		INSERT INTO user_roles (user_id, role_id)
		SELECT $1, r.id FROM roles r WHERE r.key = $2`, userID, *role)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("papel %s não encontrado", *role)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO activity_logs (actor_user_id, actor_type, action, entity_type, entity_id)
		VALUES ($1, 'system', 'users.created', 'user', $2)`, userID, userID); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	fmt.Println("usuário criado:", userID, "papel:", *role)
	var requiresMFA bool
	if err := conn.QueryRow(ctx, `SELECT requires_mfa FROM roles WHERE key = $1`, *role).Scan(&requiresMFA); err == nil && requiresMFA {
		fmt.Println("atenção: este papel exige MFA. Configure em /api/v1/auth/mfa/enroll antes de operar.")
	}
	return nil
}

func runResetPassword(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("reset-password", flag.ExitOnError)
	email := fs.String("email", "", "e-mail")
	password := fs.String("password", "", "nova senha")
	url := fs.String("url", "", "url de conexão")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *email == "" || *password == "" {
		return errors.New("-email e -password são obrigatórios")
	}
	if len(*password) < 12 {
		return errors.New("a senha deve ter ao menos 12 caracteres")
	}
	connURL, err := adminURL(*url)
	if err != nil {
		return err
	}
	conn, err := connect(ctx, connURL)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(ctx) }()

	hash, err := crypto.HashPassword(*password)
	if err != nil {
		return err
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var userID string
	err = tx.QueryRow(ctx, `
		UPDATE users
		SET password_hash = $2, failed_login_count = 0, locked_until = NULL, updated_at = now()
		WHERE lower(email) = lower($1) AND deleted_at IS NULL
		RETURNING id`, strings.TrimSpace(*email), hash).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("usuário %s não encontrado", *email)
	}
	if err != nil {
		return err
	}
	revoked, err := tx.Exec(ctx, `
		UPDATE sessions
		SET revoked_at = now(), revoked_reason = 'password_reset'
		WHERE user_id = $1 AND revoked_at IS NULL`, userID)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO activity_logs (actor_user_id, actor_type, action, entity_type, entity_id)
		VALUES ($1, 'system', 'users.password_reset', 'user', $2)`, userID, userID); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	fmt.Println("senha redefinida:", userID, "sessões revogadas:", revoked.RowsAffected())
	return nil
}

func runDisableMFA(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("disable-mfa", flag.ExitOnError)
	email := fs.String("email", "", "e-mail")
	url := fs.String("url", "", "url de conexão")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *email == "" {
		return errors.New("-email é obrigatório")
	}
	connURL, err := adminURL(*url)
	if err != nil {
		return err
	}
	conn, err := connect(ctx, connURL)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(ctx) }()

	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var userID string
	err = tx.QueryRow(ctx, `
		UPDATE users
		SET mfa_enabled = false, mfa_secret = NULL, mfa_key_version = NULL, mfa_enrolled_at = NULL, updated_at = now()
		WHERE lower(email) = lower($1) AND deleted_at IS NULL
		RETURNING id`, strings.TrimSpace(*email)).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("usuário %s não encontrado", *email)
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`DELETE FROM mfa_recovery_codes WHERE user_id = $1`, userID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO activity_logs (actor_user_id, actor_type, action, entity_type, entity_id)
		VALUES ($1, 'system', 'auth.mfa_disabled', 'user', $2)`, userID, userID); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	fmt.Println("MFA desativado:", userID)
	return nil
}

func runUnlockUser(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("unlock-user", flag.ExitOnError)
	email := fs.String("email", "", "e-mail")
	url := fs.String("url", "", "url de conexão")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *email == "" {
		return errors.New("-email é obrigatório")
	}
	connURL, err := adminURL(*url)
	if err != nil {
		return err
	}
	conn, err := connect(ctx, connURL)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(ctx) }()

	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var userID string
	err = tx.QueryRow(ctx, `
		UPDATE users
		SET failed_login_count = 0, locked_until = NULL, updated_at = now()
		WHERE lower(email) = lower($1) AND deleted_at IS NULL
		RETURNING id`, strings.TrimSpace(*email)).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("usuário %s não encontrado", *email)
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO activity_logs (actor_user_id, actor_type, action, entity_type, entity_id)
		VALUES ($1, 'system', 'users.unlocked', 'user', $2)`, userID, userID); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	fmt.Println("conta desbloqueada:", userID)
	return nil
}

var roleNamePattern = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

func runSetAppPassword(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("set-app-password", flag.ExitOnError)
	password := fs.String("password", "", "senha do papel de aplicação")
	role := fs.String("role", "hermes_app", "papel de aplicação")
	url := fs.String("url", "", "url de conexão administrativa")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *password == "" {
		return errors.New("-password é obrigatório")
	}
	if !roleNamePattern.MatchString(*role) {
		return errors.New("nome de papel inválido")
	}
	if strings.ContainsAny(*password, "'\\") {
		return errors.New("a senha não pode conter aspas simples ou barra invertida")
	}
	connURL, err := adminURL(*url)
	if err != nil {
		return err
	}
	conn, err := connect(ctx, connURL)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(ctx) }()

	statement := fmt.Sprintf("ALTER ROLE %s WITH LOGIN PASSWORD '%s'", *role, *password)
	if _, err := conn.Exec(ctx, statement); err != nil {
		return err
	}
	fmt.Println("papel de aplicação atualizado:", *role)
	return nil
}
