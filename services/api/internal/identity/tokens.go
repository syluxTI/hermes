package identity

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

const (
	purposeAccess = "access"
	purposeMFA    = "mfa"
	purposeSetup  = "mfa_setup"
)

var ErrInvalidToken = errors.New("token inválido")

type Claims struct {
	Purpose string `json:"purpose"`
	jwt.RegisteredClaims
}

type TokenIssuer struct {
	private   ed25519.PrivateKey
	public    ed25519.PublicKey
	accessTTL time.Duration
	mfaTTL    time.Duration
}

func NewTokenIssuer(seedBase64 string, accessTTL, mfaTTL time.Duration) (*TokenIssuer, error) {
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(seedBase64))
	if err != nil {
		return nil, fmt.Errorf("semente JWT inválida: %w", err)
	}
	if len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("semente JWT deve ter %d bytes em base64", ed25519.SeedSize)
	}
	private := ed25519.NewKeyFromSeed(seed)
	return &TokenIssuer{
		private:   private,
		public:    private.Public().(ed25519.PublicKey),
		accessTTL: accessTTL,
		mfaTTL:    mfaTTL,
	}, nil
}

func (t *TokenIssuer) AccessTTL() time.Duration {
	return t.accessTTL
}

func (t *TokenIssuer) IssueAccess(userID uuid.UUID) (string, error) {
	return t.issue(userID, purposeAccess, t.accessTTL)
}

func (t *TokenIssuer) IssueMFA(userID uuid.UUID) (string, error) {
	return t.issue(userID, purposeMFA, t.mfaTTL)
}

func (t *TokenIssuer) IssueSetup(userID uuid.UUID) (string, error) {
	return t.issue(userID, purposeSetup, t.mfaTTL)
}

func (t *TokenIssuer) issue(userID uuid.UUID, purpose string, ttl time.Duration) (string, error) {
	now := time.Now().UTC()
	claims := Claims{
		Purpose: purpose,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   userID.String(),
			ID:        uuid.NewString(),
			Issuer:    "hermes",
			Audience:  jwt.ClaimStrings{"hermes-api"},
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(ttl)),
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims)
	return token.SignedString(t.private)
}

func (t *TokenIssuer) Parse(tokenString, expectedPurpose string) (uuid.UUID, error) {
	parsed, err := jwt.ParseWithClaims(tokenString, &Claims{}, func(token *jwt.Token) (any, error) {
		if _, ok := token.Method.(*jwt.SigningMethodEd25519); !ok {
			return nil, ErrInvalidToken
		}
		return t.public, nil
	}, jwt.WithIssuer("hermes"), jwt.WithAudience("hermes-api"), jwt.WithExpirationRequired())
	if err != nil {
		return uuid.Nil, ErrInvalidToken
	}
	claims, ok := parsed.Claims.(*Claims)
	if !ok || claims.Purpose != expectedPurpose {
		return uuid.Nil, ErrInvalidToken
	}
	userID, err := uuid.Parse(claims.Subject)
	if err != nil {
		return uuid.Nil, ErrInvalidToken
	}
	return userID, nil
}
