package identity

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

const testSeed = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="

func newIssuer(t *testing.T, accessTTL time.Duration) *TokenIssuer {
	t.Helper()
	issuer, err := NewTokenIssuer(testSeed, accessTTL, 5*time.Minute)
	if err != nil {
		t.Fatalf("emissor não inicializou: %v", err)
	}
	return issuer
}

func TestIssueAndParseAccessToken(t *testing.T) {
	issuer := newIssuer(t, 15*time.Minute)
	userID := uuid.New()
	token, err := issuer.IssueAccess(userID)
	if err != nil {
		t.Fatalf("emissão falhou: %v", err)
	}
	parsed, err := issuer.Parse(token, purposeAccess)
	if err != nil {
		t.Fatalf("parse falhou: %v", err)
	}
	if parsed != userID {
		t.Fatalf("subject divergente: %s", parsed)
	}
}

func TestParseRejectsWrongPurpose(t *testing.T) {
	issuer := newIssuer(t, 15*time.Minute)
	token, _ := issuer.IssueMFA(uuid.New())
	if _, err := issuer.Parse(token, purposeAccess); err == nil {
		t.Fatal("token de MFA foi aceito como token de acesso")
	}
	setup, _ := issuer.IssueSetup(uuid.New())
	if _, err := issuer.Parse(setup, purposeAccess); err == nil {
		t.Fatal("token de matrícula foi aceito como token de acesso")
	}
	if _, err := issuer.Parse(setup, purposeMFA); err == nil {
		t.Fatal("token de matrícula foi aceito como segundo fator")
	}
}

func TestParseRejectsExpiredToken(t *testing.T) {
	issuer := newIssuer(t, -time.Minute)
	token, _ := issuer.IssueAccess(uuid.New())
	if _, err := issuer.Parse(token, purposeAccess); err == nil {
		t.Fatal("token expirado foi aceito")
	}
}

func TestParseRejectsTamperedToken(t *testing.T) {
	issuer := newIssuer(t, 15*time.Minute)
	token, _ := issuer.IssueAccess(uuid.New())
	if _, err := issuer.Parse(token+"x", purposeAccess); err == nil {
		t.Fatal("token adulterado foi aceito")
	}
}

func TestParseRejectsForeignSignature(t *testing.T) {
	issuer := newIssuer(t, 15*time.Minute)
	other, err := NewTokenIssuer("BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBA=", 15*time.Minute, time.Minute)
	if err != nil {
		t.Fatalf("segundo emissor não inicializou: %v", err)
	}
	token, _ := other.IssueAccess(uuid.New())
	if _, err := issuer.Parse(token, purposeAccess); err == nil {
		t.Fatal("token assinado por outra chave foi aceito")
	}
}

func TestNewTokenIssuerRejectsInvalidSeed(t *testing.T) {
	if _, err := NewTokenIssuer("c2hvcnQ=", time.Minute, time.Minute); err == nil {
		t.Fatal("semente curta deveria ser rejeitada")
	}
}

func TestPrincipalPermissions(t *testing.T) {
	principal := Principal{Permissions: []string{"clients.read", "audits.classify"}}
	if !principal.Can("clients.read") {
		t.Fatal("permissão concedida não reconhecida")
	}
	if principal.Can("disputes.authorize") {
		t.Fatal("permissão ausente foi concedida")
	}
}

func TestPrincipalRequiresMFA(t *testing.T) {
	withMFA := Principal{Roles: []RoleGrant{{RoleKey: "analyst"}, {RoleKey: "owner", RequiresMFA: true}}}
	if !withMFA.RequiresMFA() {
		t.Fatal("papel que exige MFA não foi detectado")
	}
	withoutMFA := Principal{Roles: []RoleGrant{{RoleKey: "viewer"}}}
	if withoutMFA.RequiresMFA() {
		t.Fatal("papel sem exigência de MFA foi marcado como obrigatório")
	}
}

func TestScopeOfRespectsRestriction(t *testing.T) {
	clientID := uuid.New()
	restricted := &Principal{UserID: uuid.New(), ClientIDs: []uuid.UUID{clientID}}
	scope := ScopeOf(restricted)
	if scope.All {
		t.Fatal("principal restrito recebeu escopo irrestrito")
	}
	if len(scope.ClientIDs) != 1 || scope.ClientIDs[0] != clientID {
		t.Fatal("escopo não refletiu a carteira do usuário")
	}

	unrestricted := &Principal{UserID: uuid.New(), Unscoped: true}
	if !ScopeOf(unrestricted).All {
		t.Fatal("principal irrestrito não recebeu escopo total")
	}
}
