package auth

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/MicahParks/keyfunc/v3"
	"github.com/golang-jwt/jwt/v5"
	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
)

type realmAccessClaim struct {
	Roles []string `json:"roles"`
}

type accessTokenClaims struct {
	jwt.RegisteredClaims
	PreferredUsername string           `json:"preferred_username"`
	Scope             string           `json:"scope"`
	RealmAccess       realmAccessClaim `json:"realm_access"`
}

// NewOIDCVerifier creates a TokenVerifier that validates RS256/ES256 JWTs against an OIDC JWKS endpoint.
func NewOIDCVerifier(ctx context.Context, issuerURL, resourceURL, jwksURL string) (sdkauth.TokenVerifier, error) {
	kf, err := keyfunc.NewDefaultCtx(ctx, []string{jwksURL})
	if err != nil {
		return nil, fmt.Errorf("init jwks keyfunc: %w", err)
	}

	return func(_ context.Context, token string, _ *http.Request) (*sdkauth.TokenInfo, error) {
		var claims accessTokenClaims
		parsed, err := jwt.ParseWithClaims(
			token,
			&claims,
			kf.Keyfunc,
			jwt.WithValidMethods([]string{"RS256", "ES256"}),
			jwt.WithIssuer(issuerURL),
			jwt.WithAudience(resourceURL),
			jwt.WithExpirationRequired(),
			jwt.WithLeeway(5*time.Second),
		)
		if err != nil || !parsed.Valid || claims.ExpiresAt == nil {
			return nil, fmt.Errorf("%w: %v", sdkauth.ErrInvalidToken, err)
		}

		username := strings.TrimSpace(claims.PreferredUsername)
		if username == "" {
			username = claims.Subject
		}

		roles := make([]string, len(claims.RealmAccess.Roles))
		copy(roles, claims.RealmAccess.Roles)

		return &sdkauth.TokenInfo{
			UserID:     claims.Subject,
			Expiration: claims.ExpiresAt.Time,
			Scopes:     strings.Fields(claims.Scope),
			Extra: map[string]any{
				"username": username,
				"roles":    roles,
			},
		}, nil
	}, nil
}

// NewBearerMiddleware wraps sdkauth.RequireBearerToken with RFC 9728 metadata link and required scope.
func NewBearerMiddleware(verifier sdkauth.TokenVerifier, publicBaseURL, requiredScope string) func(http.Handler) http.Handler {
	var scopes []string
	if strings.TrimSpace(requiredScope) != "" {
		scopes = []string{strings.TrimSpace(requiredScope)}
	}

	return sdkauth.RequireBearerToken(verifier, &sdkauth.RequireBearerTokenOptions{
		ResourceMetadataURL: strings.TrimRight(publicBaseURL, "/") + "/.well-known/oauth-protected-resource/mcp",
		Scopes:              scopes,
		ClockSkew:           5 * time.Second,
	})
}

// RegisterProtectedResourceRoutes mounts unauthenticated RFC 9728 metadata endpoints on mux.
func RegisterProtectedResourceRoutes(mux *http.ServeMux, resourceURL, issuerURL, requiredScope string) {
	var scopes []string
	if strings.TrimSpace(requiredScope) != "" {
		scopes = []string{strings.TrimSpace(requiredScope)}
	}

	meta := &oauthex.ProtectedResourceMetadata{
		Resource:               resourceURL,
		AuthorizationServers:   []string{issuerURL},
		ScopesSupported:        scopes,
		BearerMethodsSupported: []string{"header"},
		ResourceName:           "Metrics Explorer MCP",
	}

	handler := sdkauth.ProtectedResourceMetadataHandler(meta)
	mux.Handle("/.well-known/oauth-protected-resource/mcp", handler)
	mux.Handle("/.well-known/oauth-protected-resource", handler)
}
