package auditoria

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Application (client credentials) tokens have no user, so userinfo rejects
// them. They are verified locally against IS's signing keys instead.
const (
	tokenIssuer = "https://autenticacion.portaloas.udistrital.edu.co/oauth2/token"
	jwksURL     = "https://autenticacion.portaloas.udistrital.edu.co/oauth2/jwks"
	jwksTTL     = 6 * time.Hour
	jwksRetry   = time.Minute
	clockSkew   = time.Minute
	appPrefix   = "app:"
)

var (
	errNotAppToken = errors.New("not an application token")
	jwksHTTPClient = &http.Client{Timeout: 30 * time.Second}
	jwks           = &keySet{}
	now            = time.Now
)

type jwtHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
}

type jwtClaims struct {
	Aut      string `json:"aut"`
	Azp      string `json:"azp"`
	ClientID string `json:"client_id"`
	Exp      int64  `json:"exp"`
	Iss      string `json:"iss"`
	Nbf      int64  `json:"nbf"`
	Sub      string `json:"sub"`
}

// appToken returns the client ID and expiry of a valid application token.
// errNotAppToken means the token is not one (opaque or a user token).
func appToken(ctx context.Context, token string) (string, time.Time, error) {
	if len(token) > 7 && strings.EqualFold(token[:7], "Bearer ") {
		token = token[7:]
	}

	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", time.Time{}, errNotAppToken
	}

	var claims jwtClaims
	if decodeSegment(parts[1], &claims) != nil || claims.Aut != "APPLICATION" {
		return "", time.Time{}, errNotAppToken
	}

	var header jwtHeader
	if err := decodeSegment(parts[0], &header); err != nil {
		return "", time.Time{}, fmt.Errorf("header: %w", err)
	}
	if header.Alg != "RS256" {
		return "", time.Time{}, fmt.Errorf("algorithm %q not allowed", header.Alg)
	}

	key, err := jwks.key(ctx, header.Kid)
	if err != nil {
		return "", time.Time{}, err
	}

	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return "", time.Time{}, fmt.Errorf("signature: %w", err)
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], sig); err != nil {
		return "", time.Time{}, errors.New("invalid signature")
	}

	t := now()
	if claims.Iss != tokenIssuer {
		return "", time.Time{}, fmt.Errorf("issuer %q not allowed", claims.Iss)
	}
	exp := time.Unix(claims.Exp, 0)
	if claims.Exp == 0 || t.After(exp.Add(clockSkew)) {
		return "", time.Time{}, errors.New("token expired")
	}
	if claims.Nbf != 0 && t.Add(clockSkew).Before(time.Unix(claims.Nbf, 0)) {
		return "", time.Time{}, errors.New("token not yet valid")
	}

	id := claims.ClientID
	if id == "" {
		id = claims.Azp
	}
	if id == "" {
		id = claims.Sub
	}
	if id == "" {
		return "", time.Time{}, errors.New("token has no client id")
	}

	return id, exp, nil
}

func decodeSegment(seg string, target any) error {
	raw, err := base64.RawURLEncoding.DecodeString(seg)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, target)
}

// keySet caches IS's public keys. They are refetched after jwksTTL, or for an
// unknown kid at most once per jwksRetry; on a failed fetch the old keys stay.
type keySet struct {
	mu      sync.Mutex
	keys    map[string]*rsa.PublicKey
	fetched time.Time
	tried   time.Time
}

func (s *keySet) key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	t := now()
	key, ok := s.keys[kid]
	if ok && t.Sub(s.fetched) < jwksTTL {
		return key, nil
	}

	if t.Sub(s.tried) >= jwksRetry {
		s.tried = t
		if keys, err := fetchKeys(ctx); err != nil {
			if s.keys == nil {
				return nil, fmt.Errorf("jwks: %w", err)
			}
		} else {
			s.keys, s.fetched = keys, t
		}
	}

	if key, ok := s.keys[kid]; ok {
		return key, nil
	}
	return nil, fmt.Errorf("unknown key %q", kid)
}

func fetchKeys(ctx context.Context) (map[string]*rsa.PublicKey, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, jwksURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := jwksHTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}

	var body struct {
		Keys []struct {
			Kid string `json:"kid"`
			Kty string `json:"kty"`
			Use string `json:"use"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, err
	}

	keys := make(map[string]*rsa.PublicKey)
	for _, k := range body.Keys {
		if k.Kty != "RSA" || k.Kid == "" || (k.Use != "" && k.Use != "sig") {
			continue
		}
		n, errN := base64.RawURLEncoding.DecodeString(k.N)
		e, errE := base64.RawURLEncoding.DecodeString(k.E)
		if errN != nil || errE != nil || len(e) == 0 || len(e) > 4 {
			continue
		}
		keys[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	}
	if len(keys) == 0 {
		return nil, errors.New("no usable keys")
	}

	return keys, nil
}
