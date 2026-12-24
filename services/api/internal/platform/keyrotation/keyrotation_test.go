package keyrotation_test

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/platform/crypto"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
	"github.com/sylux/hermes/services/api/internal/platform/keyrotation"
	"github.com/sylux/hermes/services/api/internal/platform/migrate"
)

type segredos struct {
	userID       uuid.UUID
	clientID     uuid.UUID
	companyID    uuid.UUID
	accountID    uuid.UUID
	credentialID uuid.UUID
	mfaSecret    string
	accountNum   string
	credential   string
}

func chaveNova(t *testing.T) string {
	t.Helper()
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		t.Fatalf("geração de chave falhou: %v", err)
	}
	return base64.StdEncoding.EncodeToString(buf)
}

func conexaoAdmin(t *testing.T) *pgx.Conn {
	t.Helper()
	bruta := strings.TrimSpace(os.Getenv("HERMES_TEST_ADMIN_URL"))
	if bruta == "" {
		bruta = strings.TrimSpace(os.Getenv("HERMES_MIGRATION_URL"))
	}
	if bruta == "" {
		t.Skip("HERMES_TEST_ADMIN_URL/HERMES_MIGRATION_URL não definidas: teste de banco ignorado")
	}
	ctx := context.Background()

	destino, err := url.Parse(bruta)
	if err != nil {
		t.Fatalf("url administrativa inválida: %v", err)
	}
	nome := "rotacao_teste_" + strings.ReplaceAll(uuid.NewString()[:8], "-", "")

	administrativa, err := pgx.Connect(ctx, bruta)
	if err != nil {
		t.Fatalf("conexão administrativa falhou: %v", err)
	}
	defer func() { _ = administrativa.Close(context.Background()) }()

	if _, err := administrativa.Exec(ctx, "CREATE DATABASE "+nome); err != nil {
		t.Skipf("sem privilégio para criar banco de teste isolado: %v", err)
	}
	t.Cleanup(func() {
		limpeza, err := pgx.Connect(context.Background(), bruta)
		if err != nil {
			return
		}
		defer func() { _ = limpeza.Close(context.Background()) }()
		_, _ = limpeza.Exec(context.Background(),
			"SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1", nome)
		_, _ = limpeza.Exec(context.Background(), "DROP DATABASE IF EXISTS "+nome)
	})

	destino.Path = "/" + nome
	conn, err := pgx.Connect(ctx, destino.String())
	if err != nil {
		t.Fatalf("conexão com o banco de teste falhou: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })

	if _, err := migrate.Up(ctx, conn, migracoesDir(t)); err != nil {
		t.Fatalf("aplicação das migrações no banco isolado falhou: %v", err)
	}
	return conn
}

func migracoesDir(t *testing.T) string {
	t.Helper()
	candidatos := []string{
		filepath.Join("..", "..", "..", "..", "..", "db", "migrations"),
		filepath.Join("..", "..", "..", "..", "db", "migrations"),
	}
	for _, candidato := range candidatos {
		if _, err := os.Stat(candidato); err == nil {
			return candidato
		}
	}
	t.Skip("diretório de migrações não encontrado a partir do pacote")
	return ""
}

func semear(t *testing.T, conn *pgx.Conn, antiga *crypto.Cipher, versao int) segredos {
	t.Helper()
	ctx := context.Background()
	s := segredos{
		mfaSecret:  "JBSWY3DPEHPK3PXP" + uuid.NewString()[:8],
		accountNum: "123456789012",
		credential: `{"api_key":"` + uuid.NewString() + `"}`,
	}
	sufixo := uuid.NewString()[:8]

	selar := func(valor string) []byte {
		t.Helper()
		sealed, err := antiga.Seal([]byte(valor))
		if err != nil {
			t.Fatalf("cifragem falhou: %v", err)
		}
		return sealed
	}

	err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx,
			`INSERT INTO users (email, full_name, password_hash, status, mfa_secret, mfa_key_version, mfa_enabled)
			 VALUES ($1, $2, 'x', 'active', $3, $4, true) RETURNING id`,
			"rotacao-"+sufixo+"@hermes.test", "Rotação "+sufixo, selar(s.mfaSecret), versao).Scan(&s.userID); err != nil {
			return fmt.Errorf("usuário: %w", err)
		}
		if err := tx.QueryRow(ctx,
			`INSERT INTO clients (legal_name, tax_id, status, created_by)
			 VALUES ($1, $2, 'active', $3) RETURNING id`,
			"Cliente Rotação "+sufixo, dbtest.UniqueTaxID(), s.userID).Scan(&s.clientID); err != nil {
			return fmt.Errorf("cliente: %w", err)
		}
		if err := tx.QueryRow(ctx,
			`INSERT INTO companies (client_id, legal_name, tax_id) VALUES ($1, $2, $3) RETURNING id`,
			s.clientID, "Empresa Rotação "+sufixo, dbtest.UniqueTaxID()).Scan(&s.companyID); err != nil {
			return fmt.Errorf("empresa: %w", err)
		}
		if err := tx.QueryRow(ctx,
			`INSERT INTO financial_accounts (client_id, company_id, kind, display_name, institution_name,
				account_number_encrypted, account_number_masked, account_number_key_version)
			 VALUES ($1, $2, 'bank_account', $3, 'Banco Rotação', $4, $5, $6) RETURNING id`,
			s.clientID, s.companyID, "Conta Rotação "+sufixo, selar(s.accountNum),
			"****"+s.accountNum[len(s.accountNum)-4:], versao).Scan(&s.accountID); err != nil {
			return fmt.Errorf("conta: %w", err)
		}
		if err := tx.QueryRow(ctx,
			`INSERT INTO instance_credentials (key, encrypted_value, key_version, fingerprint)
			 VALUES ($1, $2, $3, $4) RETURNING id`,
			"ai.api_key", selar(s.credential), versao, "0123456789ab").Scan(&s.credentialID); err != nil {
			return fmt.Errorf("credencial: %w", err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("semeadura falhou: %v", err)
	}

	t.Cleanup(func() {
		limpar(t, conn, s)
	})
	return s
}

func limpar(t *testing.T, conn *pgx.Conn, s segredos) {
	t.Helper()
	ctx := context.Background()
	_ = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL session_replication_role = replica`); err != nil {
			return err
		}
		for _, comando := range []string{
			`DELETE FROM instance_credentials WHERE id = $1`,
		} {
			if _, err := tx.Exec(ctx, comando, s.credentialID); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM financial_accounts WHERE id = $1`, s.accountID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM companies WHERE id = $1`, s.companyID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM clients WHERE id = $1`, s.clientID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM users WHERE id = $1`, s.userID); err != nil {
			return err
		}
		return nil
	})
	_, _ = conn.Exec(ctx, `ALTER TABLE encryption_key_rotations DISABLE TRIGGER encryption_key_rotations_guard`)
	_, _ = conn.Exec(ctx, `DELETE FROM encryption_key_rotations WHERE actor LIKE 'teste-%'`)
	_, _ = conn.Exec(ctx, `ALTER TABLE encryption_key_rotations ENABLE TRIGGER encryption_key_rotations_guard`)
}

func TestRotacaoRecifraTudoEAChaveNovaAbreSozinha(t *testing.T) {
	conn := conexaoAdmin(t)
	ctx := context.Background()

	chaveAntiga := chaveNova(t)
	chaveVigente := chaveNova(t)
	antiga, err := crypto.NewVersionedCipher(chaveAntiga, 1, nil)
	if err != nil {
		t.Fatalf("cifra antiga falhou: %v", err)
	}
	s := semear(t, conn, antiga, 1)

	anel, err := crypto.NewVersionedCipher(chaveVigente, 2, map[int]string{1: chaveAntiga})
	if err != nil {
		t.Fatalf("anel de chaves falhou: %v", err)
	}

	resultado, err := keyrotation.Run(ctx, conn, anel, keyrotation.Options{
		FromVersion: 1, ToVersion: 2, Batch: 2, Actor: "teste-" + uuid.NewString()[:6],
	})
	if err != nil {
		t.Fatalf("rotação falhou: %v", err)
	}
	for _, tabela := range []string{"users", "financial_accounts", "instance_credentials"} {
		if resultado.Rotated[tabela] < 1 {
			t.Fatalf("%s: esperava ao menos 1 linha recifrada, veio %d", tabela, resultado.Rotated[tabela])
		}
	}

	restante, err := keyrotation.CountPending(ctx, conn, 1)
	if err != nil {
		t.Fatalf("contagem falhou: %v", err)
	}
	for tabela, quantidade := range restante {
		if quantidade > 0 {
			t.Fatalf("%s ainda tem %d linha(s) na versão 1", tabela, quantidade)
		}
	}

	somenteNova, err := crypto.NewVersionedCipher(chaveVigente, 2, nil)
	if err != nil {
		t.Fatalf("cifra só com a chave nova falhou: %v", err)
	}
	conferir := func(tabela, coluna, versaoColuna string, id uuid.UUID, esperado string) {
		t.Helper()
		var payload []byte
		var versao int
		query := fmt.Sprintf(`SELECT %s, %s FROM %s WHERE id = $1`, coluna, versaoColuna, tabela)
		if err := conn.QueryRow(ctx, query, id).Scan(&payload, &versao); err != nil {
			t.Fatalf("%s: leitura falhou: %v", tabela, err)
		}
		if versao != 2 {
			t.Fatalf("%s: versão gravada %d, esperada 2", tabela, versao)
		}
		plano, err := somenteNova.OpenVersion(payload, versao)
		if err != nil {
			t.Fatalf("%s: a chave nova sozinha precisa abrir o registro: %v", tabela, err)
		}
		if string(plano) != esperado {
			t.Fatalf("%s: conteúdo decifrado difere do original", tabela)
		}
	}
	conferir("users", "mfa_secret", "mfa_key_version", s.userID, s.mfaSecret)
	conferir("financial_accounts", "account_number_encrypted", "account_number_key_version", s.accountID, s.accountNum)
	conferir("instance_credentials", "encrypted_value", "key_version", s.credentialID, s.credential)

	var status string
	var contagens map[string]any
	if err := conn.QueryRow(ctx,
		`SELECT status, counts FROM encryption_key_rotations
		  WHERE from_version = 1 AND to_version = 2 ORDER BY started_at DESC LIMIT 1`).
		Scan(&status, &contagens); err != nil {
		t.Fatalf("a trilha precisa registrar a rotação: %v", err)
	}
	if status != "completed" {
		t.Fatalf("status registrado %q", status)
	}
}

func TestRotacaoEIdempotenteEReentrante(t *testing.T) {
	conn := conexaoAdmin(t)
	ctx := context.Background()

	chaveAntiga := chaveNova(t)
	chaveVigente := chaveNova(t)
	antiga, _ := crypto.NewVersionedCipher(chaveAntiga, 1, nil)
	s := semear(t, conn, antiga, 1)
	anel, _ := crypto.NewVersionedCipher(chaveVigente, 2, map[int]string{1: chaveAntiga})

	primeira, err := keyrotation.Run(ctx, conn, anel, keyrotation.Options{
		FromVersion: 1, ToVersion: 2, Batch: 1, Actor: "teste-" + uuid.NewString()[:6],
	})
	if err != nil {
		t.Fatalf("primeira rotação falhou: %v", err)
	}
	if primeira.Rotated["users"] < 1 {
		t.Fatal("a primeira rotação precisa recifrar o usuário semeado")
	}

	segunda, err := keyrotation.Run(ctx, conn, anel, keyrotation.Options{
		FromVersion: 1, ToVersion: 2, Batch: 1, Actor: "teste-" + uuid.NewString()[:6],
	})
	if err != nil {
		t.Fatalf("segunda rotação falhou: %v", err)
	}
	total := 0
	for _, quantidade := range segunda.Pending {
		total += quantidade
	}
	if total != 0 {
		t.Fatalf("a segunda execução não deveria encontrar nada pendente, encontrou %d", total)
	}

	var payload []byte
	if err := conn.QueryRow(ctx, `SELECT mfa_secret FROM users WHERE id = $1`, s.userID).Scan(&payload); err != nil {
		t.Fatalf("leitura falhou: %v", err)
	}
	plano, err := anel.OpenVersion(payload, 2)
	if err != nil || string(plano) != s.mfaSecret {
		t.Fatalf("o segredo precisa continuar íntegro após duas execuções (erro: %v)", err)
	}
}

func TestRotacaoRecusaConfiguracaoPerigosa(t *testing.T) {
	conn := conexaoAdmin(t)
	ctx := context.Background()
	chave := chaveNova(t)

	t.Run("sem a chave anterior não há como decifrar", func(t *testing.T) {
		semPrevia, err := crypto.NewVersionedCipher(chave, 2, nil)
		if err != nil {
			t.Fatalf("cifra falhou: %v", err)
		}
		_, err = keyrotation.Run(ctx, conn, semPrevia, keyrotation.Options{
			FromVersion: 1, ToVersion: 2, Batch: 10, Actor: "teste-guarda",
		})
		if err == nil || !strings.Contains(err.Error(), "nenhuma chave configurada") {
			t.Fatalf("esperava recusa por falta da chave anterior, veio %v", err)
		}
	})

	t.Run("versão nova precisa ser maior", func(t *testing.T) {
		anel, _ := crypto.NewVersionedCipher(chave, 2, map[int]string{1: chaveNova(t)})
		if _, err := keyrotation.Run(ctx, conn, anel, keyrotation.Options{
			FromVersion: 2, ToVersion: 2, Batch: 10, Actor: "teste-guarda",
		}); err == nil {
			t.Fatal("rotação para a mesma versão deveria ser recusada")
		}
	})

	t.Run("a chave vigente precisa ser a de destino", func(t *testing.T) {
		anel, _ := crypto.NewVersionedCipher(chave, 2, map[int]string{1: chaveNova(t)})
		if _, err := keyrotation.Run(ctx, conn, anel, keyrotation.Options{
			FromVersion: 1, ToVersion: 3, Batch: 10, Actor: "teste-guarda",
		}); err == nil {
			t.Fatal("destino diferente da versão da chave vigente deveria ser recusado")
		}
	})

	t.Run("lote fora da faixa", func(t *testing.T) {
		anel, _ := crypto.NewVersionedCipher(chave, 2, map[int]string{1: chaveNova(t)})
		for _, lote := range []int{0, -1, 5001} {
			if _, err := keyrotation.Run(ctx, conn, anel, keyrotation.Options{
				FromVersion: 1, ToVersion: 2, Batch: lote, Actor: "teste-guarda",
			}); err == nil {
				t.Fatalf("lote %d deveria ser recusado", lote)
			}
		}
	})

	t.Run("chave anterior igual ou maior que a vigente", func(t *testing.T) {
		if _, err := crypto.NewVersionedCipher(chave, 2, map[int]string{2: chaveNova(t)}); err == nil {
			t.Fatal("chave anterior na mesma versão deveria ser recusada")
		}
		if _, err := crypto.NewVersionedCipher(chave, 2, map[int]string{3: chaveNova(t)}); err == nil {
			t.Fatal("chave anterior em versão maior deveria ser recusada")
		}
	})
}

func TestAnelDeChavesAbrePorVersao(t *testing.T) {
	chaveUm := chaveNova(t)
	chaveDois := chaveNova(t)

	v1, err := crypto.NewVersionedCipher(chaveUm, 1, nil)
	if err != nil {
		t.Fatalf("cifra v1 falhou: %v", err)
	}
	anel, err := crypto.NewVersionedCipher(chaveDois, 2, map[int]string{1: chaveUm})
	if err != nil {
		t.Fatalf("anel falhou: %v", err)
	}

	antigo, err := v1.Seal([]byte("segredo cifrado com a chave antiga"))
	if err != nil {
		t.Fatalf("cifragem falhou: %v", err)
	}
	novo, err := anel.Seal([]byte("segredo cifrado com a chave nova"))
	if err != nil {
		t.Fatalf("cifragem falhou: %v", err)
	}

	if plano, err := anel.Open(antigo); err != nil || string(plano) != "segredo cifrado com a chave antiga" {
		t.Fatalf("o anel precisa abrir o que foi cifrado com a chave anterior (erro: %v)", err)
	}
	if plano, err := anel.Open(novo); err != nil || string(plano) != "segredo cifrado com a chave nova" {
		t.Fatalf("o anel precisa abrir o que ele mesmo cifrou (erro: %v)", err)
	}
	if _, err := anel.OpenVersion(antigo, 2); err == nil {
		t.Fatal("abrir conteúdo da v1 declarando v2 deveria falhar")
	}
	if _, err := anel.OpenVersion(novo, 3); !errors.Is(err, crypto.ErrNoKeyForVersion) {
		t.Fatalf("versão desconhecida deveria devolver ErrNoKeyForVersion, veio %v", err)
	}
	if anel.Version() != 2 {
		t.Fatalf("versão vigente do anel %d", anel.Version())
	}
	if len(anel.KnownVersions()) != 2 {
		t.Fatalf("o anel deveria conhecer 2 versões, conhece %d", len(anel.KnownVersions()))
	}

	somenteNova, _ := crypto.NewVersionedCipher(chaveDois, 2, nil)
	if _, err := somenteNova.Open(antigo); err == nil {
		t.Fatal("sem a chave anterior, conteúdo antigo não pode ser aberto: é exatamente o risco da rotação")
	}

	for _, invalida := range []string{"", "chave-curta", base64.StdEncoding.EncodeToString([]byte("1234567890123456"))} {
		if _, err := crypto.NewVersionedCipher(invalida, 1, nil); err == nil {
			t.Fatalf("chave inválida %q deveria ser recusada", invalida)
		}
	}
	if _, err := crypto.NewVersionedCipher(chaveUm, 0, nil); err == nil {
		t.Fatal("versão zero deveria ser recusada")
	}
}
