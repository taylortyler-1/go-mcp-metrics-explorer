package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
)

type jwksFixture struct {
	key    *rsa.PrivateKey
	kid    string
	server *httptest.Server
}

func newJWKSFixture(t *testing.T) *jwksFixture {
	t.Helper()

	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey failed: %v", err)
	}
	const kid = "test-key-1"

	nEnc := base64.RawURLEncoding.EncodeToString(priv.N.Bytes())
	eEnc := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(priv.E)).Bytes())

	payload := map[string]any{
		"keys": []map[string]any{
			{
				"kty": "RSA",
				"use": "sig",
				"alg": "RS256",
				"kid": kid,
				"n":   nEnc,
				"e":   eEnc,
			},
		},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(payload)
	}))
	t.Cleanup(srv.Close)

	return &jwksFixture{key: priv, kid: kid, server: srv}
}

func (f *jwksFixture) signRS256(t *testing.T, claims accessTokenClaims) string {
	t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tok.Header["kid"] = f.kid
	signed, err := tok.SignedString(f.key)
	if err != nil {
		t.Fatalf("SignedString failed: %v", err)
	}
	return signed
}

func TestOIDCVerifierAndBearerMiddleware(t *testing.T) {
	t.Parallel()

	const (
		issuerURL     = "https://auth.example.com/realms/mcp"
		resourceURL   = "http://localhost:8080/mcp"
		publicBaseURL = "http://localhost:8080"
		requiredScope = "mcp:tools"
	)

	fix := newJWKSFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	verifier, err := NewOIDCVerifier(ctx, issuerURL, resourceURL, fix.server.URL)
	if err != nil {
		t.Fatalf("NewOIDCVerifier failed: %v", err)
	}

	var gotCaller Caller
	handler := NewBearerMiddleware(verifier, publicBaseURL, requiredScope)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := CallerFromRequest(r.Context(), nil)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		gotCaller = c
		w.WriteHeader(http.StatusOK)
	}))

	validClaims := func() accessTokenClaims {
		now := time.Now()
		return accessTokenClaims{
			RegisteredClaims: jwt.RegisteredClaims{
				Subject:   "user-bob-123",
				Issuer:    issuerURL,
				Audience:  jwt.ClaimStrings{resourceURL},
				IssuedAt:  jwt.NewNumericDate(now.Add(-time.Minute)),
				ExpiresAt: jwt.NewNumericDate(now.Add(10 * time.Minute)),
			},
			PreferredUsername: "bob",
			Scope:             "openid mcp:tools",
			RealmAccess:       realmAccessClaim{Roles: []string{"analyst", "finance"}},
		}
	}

	// 1. Valid RS256 token -> 200 OK and Caller extracted properly.
	req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+fix.signRS256(t, validClaims()))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid token status = %d, want 200 (body=%q)", rec.Code, rec.Body.String())
	}
	if gotCaller.Sub != "user-bob-123" || gotCaller.Username != "bob" {
		t.Errorf("Caller = %+v, want sub=user-bob-123 username=bob", gotCaller)
	}
	if !slices.Equal(gotCaller.Roles, []string{"analyst", "finance"}) {
		t.Errorf("Caller.Roles = %v, want [analyst finance]", gotCaller.Roles)
	}

	// 2. Wrong audience -> 401 with WWW-Authenticate resource_metadata=.
	wrongAud := validClaims()
	wrongAud.Audience = jwt.ClaimStrings{"http://other-service/mcp"}
	req = httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+fix.signRS256(t, wrongAud))
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong aud status = %d, want 401", rec.Code)
	}
	if wwwAuth := rec.Header().Get("WWW-Authenticate"); !strings.Contains(wwwAuth, "resource_metadata=") {
		t.Errorf("WWW-Authenticate = %q, want resource_metadata=", wwwAuth)
	}

	// 3. Wrong issuer -> 401.
	wrongIss := validClaims()
	wrongIss.Issuer = "https://evil.example.com"
	req = httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+fix.signRS256(t, wrongIss))
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong iss status = %d, want 401", rec.Code)
	}

	// 4. Expired token -> 401.
	expired := validClaims()
	expired.ExpiresAt = jwt.NewNumericDate(time.Now().Add(-5 * time.Minute))
	req = httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+fix.signRS256(t, expired))
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expired token status = %d, want 401", rec.Code)
	}

	// 5. HS256 algorithm confusion attempt -> 401.
	hsTok := jwt.NewWithClaims(jwt.SigningMethodHS256, validClaims())
	hsSigned, err := hsTok.SignedString([]byte("not-an-rsa-key"))
	if err != nil {
		t.Fatalf("HS256 SignedString failed: %v", err)
	}
	req = httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+hsSigned)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("HS256 confusion status = %d, want 401", rec.Code)
	}

	// 6. Missing required scope -> 403 Forbidden.
	missingScope := validClaims()
	missingScope.Scope = "openid profile"
	req = httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+fix.signRS256(t, missingScope))
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("missing scope status = %d, want 403", rec.Code)
	}
}

func TestDevAuthMiddlewareAndProtectedResourceRoutes(t *testing.T) {
	t.Parallel()

	var gotCaller Caller
	devHandler := NewDevAuthMiddleware("alice", nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := CallerFromRequest(r.Context(), nil)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		gotCaller = c
		w.WriteHeader(http.StatusOK)
	}))

	// Default persona (alice).
	req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	rec := httptest.NewRecorder()
	devHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("dev default status = %d, want 200", rec.Code)
	}
	if gotCaller.Username != "alice" || !slices.Equal(gotCaller.Roles, []string{"analyst"}) {
		t.Errorf("dev default caller = %+v, want alice [analyst]", gotCaller)
	}

	// X-Debug-User: bob override.
	req = httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.Header.Set("X-Debug-User", "bob")
	rec = httptest.NewRecorder()
	devHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("dev bob status = %d, want 200", rec.Code)
	}
	if gotCaller.Username != "bob" || !slices.Equal(gotCaller.Roles, []string{"analyst", "finance"}) {
		t.Errorf("dev bob caller = %+v, want bob [analyst finance]", gotCaller)
	}

	// RFC 9728 metadata endpoints.
	mux := http.NewServeMux()
	RegisterProtectedResourceRoutes(mux, "http://localhost:8080/mcp", "http://localhost:8081/realms/mcp", "mcp:tools")
	for _, path := range []string{"/.well-known/oauth-protected-resource/mcp", "/.well-known/oauth-protected-resource"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", path, rec.Code)
		}
		var meta oauthex.ProtectedResourceMetadata
		if err := json.Unmarshal(rec.Body.Bytes(), &meta); err != nil {
			t.Fatalf("unmarshal metadata from %s failed: %v", path, err)
		}
		if meta.Resource != "http://localhost:8080/mcp" {
			t.Errorf("%s resource = %q, want http://localhost:8080/mcp", path, meta.Resource)
		}
		if !slices.Equal(meta.AuthorizationServers, []string{"http://localhost:8081/realms/mcp"}) {
			t.Errorf("%s auth servers = %v", path, meta.AuthorizationServers)
		}
	}
}

func TestDevAuthOverridesAndCallerExtraction(t *testing.T) {
	t.Parallel()

	var gotCaller Caller
	devHandler := NewDevAuthMiddleware("custom", []string{"sre"})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := CallerFromRequest(r.Context(), nil)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		gotCaller = c
		w.WriteHeader(http.StatusOK)
	}))

	// Default custom user and default roles override.
	req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	rec := httptest.NewRecorder()
	devHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("dev default override status = %d, want 200", rec.Code)
	}
	if gotCaller.Username != "custom" || !slices.Equal(gotCaller.Roles, []string{"sre"}) {
		t.Errorf("dev default override caller = %+v, want custom [sre]", gotCaller)
	}

	// X-Debug-User + X-Debug-Roles CSV override.
	req = httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.Header.Set("X-Debug-User", "customuser")
	req.Header.Set("X-Debug-Roles", "finance, sre")
	rec = httptest.NewRecorder()
	devHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("dev CSV roles override status = %d, want 200", rec.Code)
	}
	if gotCaller.Username != "customuser" || !slices.Equal(gotCaller.Roles, []string{"finance", "sre"}) {
		t.Errorf("dev CSV override caller = %+v, want customuser [finance sre]", gotCaller)
	}

	// CallerFromRequest returns error when no TokenInfo is present.
	if _, err := CallerFromRequest(context.Background(), nil); err == nil {
		t.Fatal("CallerFromRequest with no TokenInfo expected error, got nil")
	}

	// CallerFromRequest extracts []any roles from req.Extra.TokenInfo.Extra["roles"].
	callReq := &mcp.CallToolRequest{
		Extra: &mcp.RequestExtra{
			TokenInfo: &sdkauth.TokenInfo{
				UserID: "user-any-roles",
				Extra: map[string]any{
					"username": "dana",
					"roles":    []any{"analyst", "finance"},
				},
			},
		},
	}
	caller, err := CallerFromRequest(context.Background(), callReq)
	if err != nil {
		t.Fatalf("CallerFromRequest([]any roles) failed: %v", err)
	}
	if caller.Sub != "user-any-roles" || caller.Username != "dana" || !slices.Equal(caller.Roles, []string{"analyst", "finance"}) {
		t.Errorf("CallerFromRequest([]any roles) = %+v, want sub=user-any-roles username=dana roles=[analyst finance]", caller)
	}
}
