package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"

	"golang.org/x/crypto/argon2"
)

const (
	argonTime    = 3
	argonMemory  = 64 * 1024
	argonThreads = 2
	argonKeyLen  = 32
	saltLen      = 16
	KeyVersion   = 1
)

var ErrInvalidHash = errors.New("formato de hash inválido")

func HashPassword(password string) (string, error) {
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key)), nil
}

func VerifyPassword(password, encoded string) (bool, error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false, ErrInvalidHash
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil {
		return false, ErrInvalidHash
	}
	var memory uint32
	var time uint32
	var threads uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &time, &threads); err != nil {
		return false, ErrInvalidHash
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false, ErrInvalidHash
	}
	expected, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil {
		return false, ErrInvalidHash
	}
	computed := argon2.IDKey([]byte(password), salt, time, memory, threads, uint32(len(expected)))
	return subtle.ConstantTimeCompare(computed, expected) == 1, nil
}

var ErrNoKeyForVersion = errors.New("nenhuma chave configurada para a versão do registro")

type keyedAEAD struct {
	version int
	aead    cipher.AEAD
}

type Cipher struct {
	current  keyedAEAD
	previous []keyedAEAD
}

func newAEAD(base64Key string) (cipher.AEAD, error) {
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(base64Key))
	if err != nil {
		return nil, fmt.Errorf("chave de criptografia inválida: %w", err)
	}
	if len(key) != 32 {
		return nil, errors.New("chave de criptografia deve ter 32 bytes em base64")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func NewCipher(base64Key string) (*Cipher, error) {
	return NewVersionedCipher(base64Key, KeyVersion, nil)
}

func NewVersionedCipher(base64Key string, version int, previous map[int]string) (*Cipher, error) {
	if version < 1 {
		return nil, errors.New("versão da chave de criptografia deve ser 1 ou maior")
	}
	aead, err := newAEAD(base64Key)
	if err != nil {
		return nil, err
	}
	c := &Cipher{current: keyedAEAD{version: version, aead: aead}}
	for previousVersion, previousKey := range previous {
		if previousVersion < 1 {
			return nil, errors.New("versão de chave anterior deve ser 1 ou maior")
		}
		if previousVersion >= version {
			return nil, fmt.Errorf("chave anterior de versão %d não pode ser igual ou maior que a vigente %d",
				previousVersion, version)
		}
		previousAEAD, err := newAEAD(previousKey)
		if err != nil {
			return nil, fmt.Errorf("chave anterior de versão %d: %w", previousVersion, err)
		}
		c.previous = append(c.previous, keyedAEAD{version: previousVersion, aead: previousAEAD})
	}
	sort.Slice(c.previous, func(i, j int) bool { return c.previous[i].version > c.previous[j].version })
	return c, nil
}

func (c *Cipher) Version() int { return c.current.version }

func (c *Cipher) KnownVersions() []int {
	versions := []int{c.current.version}
	for _, key := range c.previous {
		versions = append(versions, key.version)
	}
	return versions
}

func (c *Cipher) Seal(plaintext []byte) ([]byte, error) {
	return seal(c.current.aead, plaintext)
}

func seal(aead cipher.AEAD, plaintext []byte) ([]byte, error) {
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return aead.Seal(nonce, nonce, plaintext, nil), nil
}

func open(aead cipher.AEAD, payload []byte) ([]byte, error) {
	size := aead.NonceSize()
	if len(payload) < size {
		return nil, errors.New("payload cifrado inválido")
	}
	return aead.Open(nil, payload[:size], payload[size:], nil)
}

func (c *Cipher) Open(payload []byte) ([]byte, error) {
	plaintext, err := open(c.current.aead, payload)
	if err == nil {
		return plaintext, nil
	}
	for _, key := range c.previous {
		if plaintext, previousErr := open(key.aead, payload); previousErr == nil {
			return plaintext, nil
		}
	}
	return nil, err
}

func (c *Cipher) OpenVersion(payload []byte, version int) ([]byte, error) {
	if version == c.current.version {
		return open(c.current.aead, payload)
	}
	for _, key := range c.previous {
		if key.version == version {
			return open(key.aead, payload)
		}
	}
	return nil, fmt.Errorf("%w: versão %d", ErrNoKeyForVersion, version)
}

func RandomToken(byteLen int) (string, error) {
	buf := make([]byte, byteLen)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func RandomDigits(n int) (string, error) {
	const digits = "0123456789"
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	out := make([]byte, n)
	for i, b := range buf {
		out[i] = digits[int(b)%len(digits)]
	}
	return string(out), nil
}

func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
