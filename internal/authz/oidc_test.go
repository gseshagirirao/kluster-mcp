package authz

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-jose/go-jose/v4"
	"github.com/modelcontextprotocol/go-sdk/auth"
)

const (
	testIssuer   = "https://idp.example.com"
	testAudience = "kluster-mcp"
)

type tokenMinter struct {
	t      *testing.T
	signer jose.Signer
}

func newTokenMinter(t *testing.T, key *rsa.PrivateKey) *tokenMinter {
	t.Helper()
	s, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return &tokenMinter{t: t, signer: s}
}

// mint signs claims, filling in valid iss/aud/exp/iat unless overridden.
func (m *tokenMinter) mint(claims map[string]any) string {
	m.t.Helper()
	full := map[string]any{
		"iss": testIssuer,
		"aud": testAudience,
		"sub": "1234",
		"iat": time.Now().Unix(),
		"exp": time.Now().Add(time.Hour).Unix(),
	}
	for k, v := range claims {
		if v == nil {
			delete(full, k)
		} else {
			full[k] = v
		}
	}
	payload, _ := json.Marshal(full)
	jws, err := m.signer.Sign(payload)
	if err != nil {
		m.t.Fatal(err)
	}
	tok, err := jws.CompactSerialize()
	if err != nil {
		m.t.Fatal(err)
	}
	return tok
}

func TestOIDCVerifier(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	otherKey, _ := rsa.GenerateKey(rand.Reader, 2048)

	keySet := &oidc.StaticKeySet{PublicKeys: []crypto.PublicKey{key.Public()}}
	idv := oidc.NewVerifier(testIssuer, keySet, &oidc.Config{ClientID: testAudience})
	good := newTokenMinter(t, key)
	forged := newTokenMinter(t, otherKey)

	tests := []struct {
		name       string
		cfg        OIDCConfig
		token      string
		wantUser   string
		wantGroups []string
		wantErr    bool
	}{
		{name: "valid", token: good.mint(map[string]any{"email": "alice@example.com", "email_verified": true, "groups": []string{"engineering", "sre"}}),
			wantUser: "alice@example.com", wantGroups: []string{"engineering", "sre"}},
		{name: "no groups claim", token: good.mint(map[string]any{"email": "a@x.com"}), wantUser: "a@x.com"},
		{name: "single-string groups", token: good.mint(map[string]any{"email": "a@x.com", "groups": "ops"}), wantUser: "a@x.com", wantGroups: []string{"ops"}},
		{name: "custom claims", cfg: OIDCConfig{UsernameClaim: "preferred_username", GroupsClaim: "roles"},
			token: good.mint(map[string]any{"preferred_username": "alice", "roles": []string{"admin"}}), wantUser: "alice", wantGroups: []string{"admin"}},

		{name: "unverified email", token: good.mint(map[string]any{"email": "a@x.com", "email_verified": false}), wantErr: true},
		{name: "missing username", token: good.mint(map[string]any{"groups": []string{"g"}}), wantErr: true},
		{name: "bad groups type", token: good.mint(map[string]any{"email": "a@x.com", "groups": 7}), wantErr: true},
		{name: "wrong audience", token: good.mint(map[string]any{"email": "a@x.com", "aud": "someone-else"}), wantErr: true},
		{name: "wrong issuer", token: good.mint(map[string]any{"email": "a@x.com", "iss": "https://evil.example.com"}), wantErr: true},
		{name: "expired", token: good.mint(map[string]any{"email": "a@x.com", "exp": time.Now().Add(-time.Minute).Unix()}), wantErr: true},
		{name: "wrong signing key", token: forged.mint(map[string]any{"email": "a@x.com"}), wantErr: true},
		{name: "garbage", token: "not-a-jwt", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			verify := newTokenVerifier(idv, tt.cfg, nil)
			ti, err := verify(context.Background(), tt.token, nil)
			if tt.wantErr {
				if !errors.Is(err, auth.ErrInvalidToken) {
					t.Fatalf("err = %v, want ErrInvalidToken", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("verify: %v", err)
			}
			id, ok := IdentityFromTokenInfo(ti)
			if !ok || id.User != tt.wantUser || !slices.Equal(id.Groups, tt.wantGroups) {
				t.Fatalf("identity = %+v, want user %q groups %v", id, tt.wantUser, tt.wantGroups)
			}
			if ti.Expiration.IsZero() {
				t.Error("Expiration not set")
			}
		})
	}
}
