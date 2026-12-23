package integrations

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/integrations/provider"
	"github.com/sylux/hermes/services/api/internal/platform/crypto"
)

// O cofre guarda cada credencial como um mapa de segredos cifrado com o crypto da plataforma
// (AES-256-GCM). Nada aqui devolve segredo para fora do pacote: a API só conhece CredentialInfo.

// fingerprintOf é a impressão digital curta mostrada ao operador para ele reconhecer qual credencial
// está em uso. São 48 bits do SHA-256 dos valores: não permite reconstruir o segredo.
func fingerprintOf(secrets map[string]string) string {
	h := sha256.New()
	for _, key := range secretKeys(secrets) {
		h.Write([]byte(key))
		h.Write([]byte{0})
		h.Write([]byte(secrets[key]))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// storeCredential cifra e grava a credencial, substituindo a ativa do mesmo tipo. A anterior fica no
// histórico sem o segredo (apagado na mesma transação).
func (s *Service) storeCredential(ctx context.Context, tx pgx.Tx, c *Connection, kind string, secrets map[string]string,
	expiresAt any, actor *uuid.UUID, replaceReason string) (string, error) {
	if len(secrets) == 0 {
		return "", errors.New("credencial vazia")
	}
	plain, err := json.Marshal(secrets)
	if err != nil {
		return "", err
	}
	sealed, err := s.cipher.Seal(plain)
	if err != nil {
		return "", err
	}
	if err := s.revokeCredential(ctx, tx, c.ID, kind, actor, replaceReason); err != nil {
		return "", err
	}
	fingerprint := fingerprintOf(secrets)
	_, err = tx.Exec(ctx,
		`INSERT INTO integration_credentials (client_id, integration_id, kind, encrypted_payload, key_version, fingerprint, expires_at, created_by)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		c.ClientID, c.ID, kind, sealed, crypto.KeyVersion, fingerprint, expiresAt, actor)
	return fingerprint, err
}

// revokeCredential apaga o segredo da credencial ativa do tipo, se houver, e mantém a linha como histórico.
func (s *Service) revokeCredential(ctx context.Context, tx pgx.Tx, integrationID uuid.UUID, kind string, actor *uuid.UUID, reason string) error {
	_, err := tx.Exec(ctx,
		`UPDATE integration_credentials
		    SET revoked_at = now(), revoked_by = $3, revoke_reason = $4, encrypted_payload = NULL
		  WHERE integration_id = $1 AND kind = $2 AND revoked_at IS NULL`, integrationID, kind, actor, nullable(reason))
	return err
}

// loadSecrets decifra a credencial ativa do tipo. Ausente devolve mapa vazio.
func (s *Service) loadSecrets(ctx context.Context, tx pgx.Tx, integrationID uuid.UUID, kind string) (map[string]string, error) {
	var sealed []byte
	err := tx.QueryRow(ctx,
		`SELECT encrypted_payload FROM integration_credentials
		  WHERE integration_id = $1 AND kind = $2 AND revoked_at IS NULL`, integrationID, kind).Scan(&sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	plain, err := s.cipher.Open(sealed)
	if err != nil {
		// O erro do AEAD não cita o conteúdo; ainda assim a mensagem é fixa.
		return nil, errors.New("credencial do cofre não pôde ser decifrada com a chave atual")
	}
	out := map[string]string{}
	if err := json.Unmarshal(plain, &out); err != nil {
		return nil, errors.New("credencial do cofre em formato inesperado")
	}
	return out, nil
}

// loadSession monta a sessão de acesso ao provedor: credenciais de acesso decifradas e opções da conexão.
// O segredo do webhook não entra: ele só é lido pelo receptor.
func (s *Service) loadSession(ctx context.Context, tx pgx.Tx, c *Connection) (provider.Session, error) {
	session := provider.Session{Secrets: map[string]string{}, Settings: map[string]string{}}
	for key, value := range c.Settings {
		session.Settings[key] = value
	}
	for _, kind := range []string{provider.CredAPIKey, provider.CredOAuthClient, provider.CredOAuthToken} {
		secrets, err := s.loadSecrets(ctx, tx, c.ID, kind)
		if err != nil {
			return provider.Session{}, err
		}
		for key, value := range secrets {
			session.Secrets[key] = value
		}
	}
	return session, nil
}
