package auth

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Caller represents the authenticated user identity and RBAC roles for a request.
type Caller struct {
	Sub      string
	Username string
	Roles    []string
}

var presetPersonas = map[string][]string{
	"alice":   {"analyst"},
	"bob":     {"analyst", "finance"},
	"charlie": {"analyst", "finance", "sre"},
	"admin":   {"admin"},
}

// PersonaRoles returns the preset RBAC roles for known demo personas.
func PersonaRoles(username string) ([]string, bool) {
	roles, ok := presetPersonas[strings.ToLower(strings.TrimSpace(username))]
	if !ok {
		return nil, false
	}
	out := make([]string, len(roles))
	copy(out, roles)
	return out, true
}

// ResolvePersona resolves roles for username using overrideRoles if non-empty, else presetPersonas.
func ResolvePersona(username string, overrideRoles []string) []string {
	if len(overrideRoles) > 0 {
		out := make([]string, len(overrideRoles))
		copy(out, overrideRoles)
		return out
	}
	if roles, ok := PersonaRoles(username); ok {
		return roles
	}
	return []string{}
}

// CallerFromRequest extracts the authenticated Caller from an MCP tool request or context.
func CallerFromRequest(ctx context.Context, req *mcp.CallToolRequest) (Caller, error) {
	var ti *sdkauth.TokenInfo
	if req != nil && req.Extra != nil && req.Extra.TokenInfo != nil {
		ti = req.Extra.TokenInfo
	} else {
		ti = sdkauth.TokenInfoFromContext(ctx)
	}
	if ti == nil {
		return Caller{}, errors.New("unauthenticated request")
	}

	username := ti.UserID
	if ti.Extra != nil {
		if u, ok := ti.Extra["username"].(string); ok && strings.TrimSpace(u) != "" {
			username = u
		}
	}

	return Caller{
		Sub:      ti.UserID,
		Username: username,
		Roles:    extractRoles(ti.Extra),
	}, nil
}

// NewDevAuthMiddleware returns HTTP middleware that synthesizes a verified TokenInfo
// for local development and testing using X-Debug-User / X-Debug-Roles overrides.
func NewDevAuthMiddleware(defaultUser string, defaultRoles []string) func(http.Handler) http.Handler {
	fallbackUser := strings.TrimSpace(defaultUser)
	if fallbackUser == "" {
		fallbackUser = "alice"
	}

	verifier := func(_ context.Context, _ string, r *http.Request) (*sdkauth.TokenInfo, error) {
		debugUser := strings.TrimSpace(r.Header.Get("X-Debug-User"))
		user := fallbackUser
		if debugUser != "" {
			user = debugUser
		}

		var roles []string
		if rawRoles := strings.TrimSpace(r.Header.Get("X-Debug-Roles")); rawRoles != "" {
			roles = splitCSV(rawRoles)
		} else if debugUser != "" {
			roles = ResolvePersona(user, nil)
		} else {
			roles = ResolvePersona(user, defaultRoles)
		}

		return &sdkauth.TokenInfo{
			UserID:     "dev-" + user,
			Scopes:     []string{"mcp:tools"},
			Expiration: time.Now().Add(time.Hour),
			Extra: map[string]any{
				"username": user,
				"roles":    roles,
			},
		}, nil
	}

	bearerMW := sdkauth.RequireBearerToken(verifier, &sdkauth.RequireBearerTokenOptions{
		AllowMissingExpiration: true,
	})

	return func(next http.Handler) http.Handler {
		wrapped := bearerMW(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.TrimSpace(r.Header.Get("Authorization")) == "" {
				r = r.Clone(r.Context())
				r.Header.Set("Authorization", "Bearer dev-mode")
			}
			wrapped.ServeHTTP(w, r)
		})
	}
}

func extractRoles(extra map[string]any) []string {
	if extra == nil {
		return []string{}
	}
	raw, ok := extra["roles"]
	if !ok || raw == nil {
		return []string{}
	}
	switch v := raw.(type) {
	case []string:
		out := make([]string, len(v))
		copy(out, v)
		return out
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return []string{}
	}
}

func splitCSV(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
