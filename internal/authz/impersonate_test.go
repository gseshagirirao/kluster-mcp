package authz

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

// fakeAPIServer records the impersonation headers of every request and
// answers with an empty PodList.
type fakeAPIServer struct {
	mu     sync.Mutex
	users  []string
	groups [][]string
}

func (f *fakeAPIServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.users = append(f.users, r.Header.Get("Impersonate-User"))
	f.groups = append(f.groups, r.Header.Values("Impersonate-Group"))
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"kind":"PodList","apiVersion":"v1","metadata":{},"items":[]}`))
}

func newImpersonatingClient(t *testing.T) (kubernetes.Interface, *fakeAPIServer) {
	t.Helper()
	fake := &fakeAPIServer{}
	ts := httptest.NewServer(fake)
	t.Cleanup(ts.Close)

	cfg := &rest.Config{Host: ts.URL}
	cfg.Wrap(ImpersonatingTransport(ImpersonationConfig{UserPrefix: "oidc:", GroupPrefix: "oidc:"}))
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return cs, fake
}

func TestImpersonatingTransportThroughClientGo(t *testing.T) {
	cs, fake := newImpersonatingClient(t)

	ctx := WithIdentity(context.Background(), Identity{User: "bob@example.com", Groups: []string{"sre-oncall", "system:masters"}})
	if _, err := cs.CoreV1().Pods("payments").List(ctx, metav1.ListOptions{}); err != nil {
		t.Fatalf("list pods: %v", err)
	}
	if got := fake.users[0]; got != "oidc:bob@example.com" {
		t.Errorf("Impersonate-User = %q", got)
	}
	// The group prefix turns an IdP group named system:masters into a
	// harmless oidc:system:masters.
	if want := []string{"oidc:sre-oncall", "oidc:system:masters"}; !slices.Equal(fake.groups[0], want) {
		t.Errorf("Impersonate-Group = %v, want %v", fake.groups[0], want)
	}
}

func TestImpersonatingTransportFailsClosed(t *testing.T) {
	cs, fake := newImpersonatingClient(t)

	_, err := cs.CoreV1().Pods("payments").List(context.Background(), metav1.ListOptions{})
	if err == nil || !errors.Is(err, ErrNoIdentity) {
		t.Fatalf("err = %v, want ErrNoIdentity", err)
	}
	if len(fake.users) != 0 {
		t.Fatalf("request reached the API server without an identity")
	}
}

func TestImpersonatingTransportStripsExistingHeaders(t *testing.T) {
	var got http.Header
	base := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		got = r.Header
		return &http.Response{StatusCode: 200, Body: http.NoBody, Request: r}, nil
	})
	rt := ImpersonatingTransport(ImpersonationConfig{})(base)

	req := httptest.NewRequest(http.MethodGet, "http://k8s/api", nil)
	req = req.WithContext(WithIdentity(req.Context(), Identity{User: "alice"}))
	req.Header.Set("Impersonate-User", "system:admin")
	req.Header.Add("Impersonate-Group", "system:masters")
	req.Header.Set("Impersonate-Extra-Scopes", "x")
	req.Header.Set("Impersonate-Uid", "0")

	if _, err := rt.RoundTrip(req); err != nil {
		t.Fatal(err)
	}
	if got.Get("Impersonate-User") != "alice" || got.Values("Impersonate-Group") != nil ||
		got.Get("Impersonate-Extra-Scopes") != "" || got.Get("Impersonate-Uid") != "" {
		t.Errorf("headers not sanitized: %v", got)
	}
	if req.Header.Get("Impersonate-User") != "system:admin" {
		t.Error("original request was mutated")
	}
}
