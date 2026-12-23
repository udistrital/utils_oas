package auditoria

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"strings"
	"testing"
	"time"
)

var (
	keyA = mustKey()
	keyB = mustKey()
	// A fixed clock keeps expiry checks deterministic.
	testNow = time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
)

func mustKey() *rsa.PrivateKey {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return k
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func jwksBody(keys map[string]*rsa.PrivateKey) string {
	type jwk struct {
		Kty string `json:"kty"`
		Kid string `json:"kid"`
		Use string `json:"use"`
		Alg string `json:"alg"`
		N   string `json:"n"`
		E   string `json:"e"`
	}
	var list []jwk
	for kid, k := range keys {
		list = append(list, jwk{"RSA", kid, "sig", "RS256", b64(k.N.Bytes()), b64(big.NewInt(int64(k.E)).Bytes())})
	}
	out, _ := json.Marshal(map[string]any{"keys": list})
	return string(out)
}

// sign builds an RS256 JWT with the given header and claims.
func sign(t *testing.T, key *rsa.PrivateKey, header, claims map[string]any) string {
	t.Helper()

	h, _ := json.Marshal(header)
	p, _ := json.Marshal(claims)
	input := b64(h) + "." + b64(p)

	digest := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	return input + "." + b64(sig)
}

func appClaims() map[string]any {
	return map[string]any{
		"aut":       "APPLICATION",
		"azp":       "client-123",
		"client_id": "client-123",
		"exp":       testNow.Add(time.Hour).Unix(),
		"iat":       testNow.Unix(),
		"iss":       tokenIssuer,
		"nbf":       testNow.Unix(),
		"sub":       "client-123",
	}
}

func newAppToken(t *testing.T, key *rsa.PrivateKey, kid string, edit func(map[string]any)) string {
	t.Helper()

	claims := appClaims()
	if edit != nil {
		edit(claims)
	}
	return "Bearer " + sign(t, key, map[string]any{"alg": "RS256", "kid": kid, "typ": "at+jwt"}, claims)
}

// installJWKS serves body as the JWKS, with a fresh key cache and a fixed clock.
func installJWKS(t *testing.T, body string) *stubTransport {
	t.Helper()

	stub := &stubTransport{status: http.StatusOK, body: body}
	prevClient, prevSet, prevNow := jwksHTTPClient, jwks, now
	jwksHTTPClient = &http.Client{Transport: stub}
	jwks = &keySet{}
	now = func() time.Time { return testNow }
	t.Cleanup(func() { jwksHTTPClient, jwks, now = prevClient, prevSet, prevNow })

	return stub
}

func TestAppTokenIdentifiesTheApplication(t *testing.T) {
	keysStub := installJWKS(t, jwksBody(map[string]*rsa.PrivateKey{"kid-a": keyA}))
	userinfo := setup(t, http.StatusForbidden, `{"error":"insufficient_scope"}`)
	token := newAppToken(t, keyA, "kid-a", nil)

	ctx := newCtx("api.example.com", token)
	if call(ctx, true) {
		t.Fatal("aborted, want the application token accepted")
	}

	if got := ctx.Request.Context().Value(userKey); got != (Usuario{Sub: "app:client-123"}) {
		t.Errorf("userKey = %v, want app:client-123", got)
	}
	if got := ctx.Request.Context().Value(authorizationKey); got != token {
		t.Errorf("authorizationKey = %v, want the token", got)
	}
	if userinfo.calls != 0 {
		t.Errorf("userinfo called %d times, want 0 for an application token", userinfo.calls)
	}
	if keysStub.gotURL != jwksURL {
		t.Errorf("keys fetched from %q, want %q", keysStub.gotURL, jwksURL)
	}
	if cached, err := c.Get(context.Background(), token); err != nil || cached != (Usuario{Sub: "app:client-123"}) {
		t.Errorf("cache = %v (err %v), want app:client-123", cached, err)
	}

	// The keys are cached: a second token does not fetch them again.
	if call(newCtx("api.example.com", newAppToken(t, keyA, "kid-a", func(c map[string]any) { c["jti"] = "2" })), true) {
		t.Fatal("second token rejected")
	}
	if keysStub.calls != 1 {
		t.Errorf("keys fetched %d times, want 1", keysStub.calls)
	}
}

func TestAppTokenFallsBackToClientIDClaims(t *testing.T) {
	installJWKS(t, jwksBody(map[string]*rsa.PrivateKey{"kid-a": keyA}))

	token := newAppToken(t, keyA, "kid-a", func(c map[string]any) { delete(c, "client_id") })
	id, _, err := appToken(context.Background(), token)
	if err != nil || id != "client-123" {
		t.Errorf("appToken = (%q, %v), want azp client-123", id, err)
	}
}

func TestOtherTokensStillUseUserinfo(t *testing.T) {
	installJWKS(t, jwksBody(map[string]*rsa.PrivateKey{"kid-a": keyA}))

	userToken := newAppToken(t, keyA, "kid-a", func(c map[string]any) { c["aut"] = "APPLICATION_USER" })
	for name, token := range map[string]string{
		"opaque token": "Bearer 1f0e3c9a-7b2d-4c1e-9a8f-0d6b5e4c3a21",
		"user JWT":     userToken,
	} {
		t.Run(name, func(t *testing.T) {
			stub := setup(t, http.StatusOK, `{"sub":"user-abc"}`)

			ctx := newCtx("api.example.com", token)
			if call(ctx, true) {
				t.Fatal("aborted, want the request to pass")
			}
			if stub.calls != 1 {
				t.Errorf("userinfo called %d times, want 1", stub.calls)
			}
			if got := ctx.Request.Context().Value(userKey); got != (Usuario{Sub: "user-abc"}) {
				t.Errorf("userKey = %v, want user-abc", got)
			}
		})
	}
}

func TestInvalidAppTokensAreRejected(t *testing.T) {
	cases := map[string]func(t *testing.T) string{
		"signed by another key": func(t *testing.T) string { return newAppToken(t, keyB, "kid-a", nil) },
		"tampered claims": func(t *testing.T) string {
			parts := strings.Split(newAppToken(t, keyA, "kid-a", nil), ".")
			claims := appClaims()
			claims["client_id"] = "someone-else"
			p, _ := json.Marshal(claims)
			return parts[0] + "." + b64(p) + "." + parts[2]
		},
		"expired": func(t *testing.T) string {
			return newAppToken(t, keyA, "kid-a", func(c map[string]any) { c["exp"] = testNow.Add(-2 * time.Minute).Unix() })
		},
		"no expiry": func(t *testing.T) string {
			return newAppToken(t, keyA, "kid-a", func(c map[string]any) { delete(c, "exp") })
		},
		"not yet valid": func(t *testing.T) string {
			return newAppToken(t, keyA, "kid-a", func(c map[string]any) { c["nbf"] = testNow.Add(10 * time.Minute).Unix() })
		},
		"other issuer": func(t *testing.T) string {
			return newAppToken(t, keyA, "kid-a", func(c map[string]any) { c["iss"] = "https://evil.example.com/oauth2/token" })
		},
		"alg none": func(t *testing.T) string {
			h, _ := json.Marshal(map[string]any{"alg": "none", "kid": "kid-a"})
			p, _ := json.Marshal(appClaims())
			return "Bearer " + b64(h) + "." + b64(p) + "."
		},
		"alg HS256": func(t *testing.T) string {
			return "Bearer " + sign(t, keyA, map[string]any{"alg": "HS256", "kid": "kid-a"}, appClaims())
		},
		"unknown kid": func(t *testing.T) string { return newAppToken(t, keyA, "kid-x", nil) },
		"no client id": func(t *testing.T) string {
			return newAppToken(t, keyA, "kid-a", func(c map[string]any) {
				delete(c, "client_id")
				delete(c, "azp")
				delete(c, "sub")
			})
		},
	}

	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			installJWKS(t, jwksBody(map[string]*rsa.PrivateKey{"kid-a": keyA}))
			userinfo := setup(t, http.StatusOK, `{"sub":"should-not-be-used"}`)
			token := build(t)

			ctx := newCtx("api.example.com", token)
			if !call(ctx, true) {
				t.Fatal("not rejected, want 401")
			}
			if ctx.Output.Status != http.StatusUnauthorized {
				t.Errorf("status = %d, want 401", ctx.Output.Status)
			}
			if userinfo.calls != 0 {
				t.Errorf("userinfo called %d times, want 0: an application token never falls back", userinfo.calls)
			}
			if cached, err := c.Get(context.Background(), token); err == nil {
				t.Errorf("cache holds %v, want a rejected token left uncached", cached)
			}
		})
	}
}

func TestInvalidAppTokenPassesUnidentifiedWhilePermissive(t *testing.T) {
	installJWKS(t, jwksBody(map[string]*rsa.PrivateKey{"kid-a": keyA}))
	setup(t, http.StatusOK, `{}`)

	ctx := newCtx("api.example.com", newAppToken(t, keyB, "kid-a", nil))
	if call(ctx, false) {
		t.Fatal("aborted, want the request through while permissive")
	}
	if got := ctx.Request.Context().Value(userKey); got != nil {
		t.Errorf("userKey = %v, want nil", got)
	}
}

func TestKeyRotation(t *testing.T) {
	t.Run("an unknown kid refetches the keys", func(t *testing.T) {
		stub := installJWKS(t, jwksBody(map[string]*rsa.PrivateKey{"kid-a": keyA}))
		setup(t, http.StatusOK, `{}`)

		if call(newCtx("api.example.com", newAppToken(t, keyA, "kid-a", nil)), true) {
			t.Fatal("token with the old key rejected")
		}

		stub.body = jwksBody(map[string]*rsa.PrivateKey{"kid-a": keyA, "kid-b": keyB})
		now = func() time.Time { return testNow.Add(2 * jwksRetry) }

		if call(newCtx("api.example.com", newAppToken(t, keyB, "kid-b", nil)), true) {
			t.Fatal("token with the new key rejected")
		}
		if stub.calls != 2 {
			t.Errorf("keys fetched %d times, want 2", stub.calls)
		}
	})

	t.Run("unknown kids refetch at most once per interval", func(t *testing.T) {
		stub := installJWKS(t, jwksBody(map[string]*rsa.PrivateKey{"kid-a": keyA}))
		setup(t, http.StatusOK, `{}`)

		for i := range 5 {
			if !call(newCtx("api.example.com", newAppToken(t, keyA, "kid-x", func(c map[string]any) { c["jti"] = i })), true) {
				t.Fatal("unknown kid accepted")
			}
		}
		if stub.calls != 1 {
			t.Errorf("keys fetched %d times, want 1 within the retry interval", stub.calls)
		}
	})

	t.Run("expired keys are refreshed after the TTL", func(t *testing.T) {
		stub := installJWKS(t, jwksBody(map[string]*rsa.PrivateKey{"kid-a": keyA}))
		setup(t, http.StatusOK, `{}`)

		if _, _, err := appToken(context.Background(), newAppToken(t, keyA, "kid-a", nil)); err != nil {
			t.Fatalf("appToken: %v", err)
		}

		later := testNow.Add(jwksTTL + time.Minute)
		now = func() time.Time { return later }
		token := newAppToken(t, keyA, "kid-a", func(c map[string]any) {
			c["exp"] = later.Add(time.Hour).Unix()
			c["nbf"] = later.Unix()
		})
		if _, _, err := appToken(context.Background(), token); err != nil {
			t.Fatalf("appToken after TTL: %v", err)
		}
		if stub.calls != 2 {
			t.Errorf("keys fetched %d times, want 2", stub.calls)
		}
	})

	t.Run("a failed refresh keeps the cached keys", func(t *testing.T) {
		stub := installJWKS(t, jwksBody(map[string]*rsa.PrivateKey{"kid-a": keyA}))
		setup(t, http.StatusOK, `{}`)

		if _, _, err := appToken(context.Background(), newAppToken(t, keyA, "kid-a", nil)); err != nil {
			t.Fatalf("appToken: %v", err)
		}

		stub.status = http.StatusServiceUnavailable
		later := testNow.Add(jwksTTL + time.Minute)
		now = func() time.Time { return later }
		token := newAppToken(t, keyA, "kid-a", func(c map[string]any) {
			c["exp"] = later.Add(time.Hour).Unix()
			c["nbf"] = later.Unix()
		})
		if _, _, err := appToken(context.Background(), token); err != nil {
			t.Errorf("appToken = %v, want the cached key used while IS is unavailable", err)
		}
	})

	t.Run("no keys at all rejects", func(t *testing.T) {
		stub := installJWKS(t, "")
		stub.status = http.StatusServiceUnavailable
		setup(t, http.StatusOK, `{}`)

		if !call(newCtx("api.example.com", newAppToken(t, keyA, "kid-a", nil)), true) {
			t.Fatal("accepted without any keys, want 401")
		}
	})
}

func TestAppTokenCacheEndsAtExpiry(t *testing.T) {
	installJWKS(t, jwksBody(map[string]*rsa.PrivateKey{"kid-a": keyA}))
	setup(t, http.StatusOK, `{}`)

	// Expiring in the past (within the allowed skew): accepted but not cached.
	token := newAppToken(t, keyA, "kid-a", func(c map[string]any) { c["exp"] = testNow.Add(-30 * time.Second).Unix() })
	ctx := newCtx("api.example.com", token)
	if call(ctx, true) {
		t.Fatal("aborted, want it accepted within the clock skew")
	}
	if cached, err := c.Get(context.Background(), token); err == nil {
		t.Errorf("cache holds %v, want nothing cached past expiry", cached)
	}
}
