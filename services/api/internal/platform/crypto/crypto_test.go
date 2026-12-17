package crypto

import (
	"strings"
	"testing"
)

func TestHashPasswordVerify(t *testing.T) {
	hash, err := HashPassword("senha-forte-de-teste")
	if err != nil {
		t.Fatalf("hash falhou: %v", err)
	}
	if !strings.HasPrefix(hash, "$argon2id$") {
		t.Fatalf("formato inesperado: %s", hash)
	}
	ok, err := VerifyPassword("senha-forte-de-teste", hash)
	if err != nil || !ok {
		t.Fatalf("verificação da senha correta falhou: ok=%v err=%v", ok, err)
	}
	ok, err = VerifyPassword("senha-errada", hash)
	if err != nil {
		t.Fatalf("verificação retornou erro inesperado: %v", err)
	}
	if ok {
		t.Fatal("senha incorreta foi aceita")
	}
}

func TestHashPasswordUsesDistinctSalts(t *testing.T) {
	first, _ := HashPassword("mesma-senha")
	second, _ := HashPassword("mesma-senha")
	if first == second {
		t.Fatal("dois hashes da mesma senha ficaram idênticos")
	}
}

func TestVerifyPasswordRejectsMalformedHash(t *testing.T) {
	if _, err := VerifyPassword("x", "nao-e-um-hash"); err == nil {
		t.Fatal("hash malformado deveria retornar erro")
	}
}

func TestCipherRoundTrip(t *testing.T) {
	key := "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	cipher, err := NewCipher(key)
	if err != nil {
		t.Fatalf("cifra não inicializou: %v", err)
	}
	plaintext := []byte("JBSWY3DPEHPK3PXP")
	sealed, err := cipher.Seal(plaintext)
	if err != nil {
		t.Fatalf("seal falhou: %v", err)
	}
	if string(sealed) == string(plaintext) {
		t.Fatal("payload cifrado igual ao texto claro")
	}
	opened, err := cipher.Open(sealed)
	if err != nil {
		t.Fatalf("open falhou: %v", err)
	}
	if string(opened) != string(plaintext) {
		t.Fatalf("texto recuperado divergente: %s", opened)
	}
}

func TestCipherRejectsTamperedPayload(t *testing.T) {
	cipher, _ := NewCipher("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	sealed, _ := cipher.Seal([]byte("segredo"))
	sealed[len(sealed)-1] ^= 0xFF
	if _, err := cipher.Open(sealed); err == nil {
		t.Fatal("payload adulterado foi aceito")
	}
}

func TestNewCipherRejectsShortKey(t *testing.T) {
	if _, err := NewCipher("c2hvcnQ="); err == nil {
		t.Fatal("chave curta deveria ser rejeitada")
	}
}

func TestRandomTokenIsUnique(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		token, err := RandomToken(32)
		if err != nil {
			t.Fatalf("geração falhou: %v", err)
		}
		if seen[token] {
			t.Fatal("token repetido gerado")
		}
		seen[token] = true
	}
}

func TestHashTokenIsStable(t *testing.T) {
	if HashToken("abc") != HashToken("abc") {
		t.Fatal("hash de token não é determinístico")
	}
	if HashToken("abc") == HashToken("abd") {
		t.Fatal("hashes distintos colidiram")
	}
}

func TestRandomDigits(t *testing.T) {
	code, err := RandomDigits(10)
	if err != nil {
		t.Fatalf("geração falhou: %v", err)
	}
	if len(code) != 10 {
		t.Fatalf("tamanho inesperado: %d", len(code))
	}
	for _, r := range code {
		if r < '0' || r > '9' {
			t.Fatalf("caractere não numérico: %c", r)
		}
	}
}
