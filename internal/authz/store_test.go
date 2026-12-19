package authz

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
)

func TestStoreReload(t *testing.T) {
	file := filepath.Join(t.TempDir(), "policy.yaml")
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	write("version: 1\nroles:\n  r: {tools: [list_pods]}\nbindings:\n  - {role: r, groups: [g]}\n")
	s, err := NewStore(file, logger)
	if err != nil {
		t.Fatal(err)
	}
	id := Identity{User: "u", Groups: []string{"g"}}
	if !s.Policy().CanSeeTool(id, "list_pods") {
		t.Fatal("initial policy should grant list_pods")
	}

	if changed, err := s.Reload(); err != nil || changed {
		t.Fatalf("Reload of unchanged file = %v, %v; want false, nil", changed, err)
	}

	write("version: 1\nroles:\n  r: {tools: [list_nodes]}\nbindings:\n  - {role: r, groups: [g]}\n")
	if changed, err := s.Reload(); err != nil || !changed {
		t.Fatalf("Reload of changed file = %v, %v; want true, nil", changed, err)
	}
	if s.Policy().CanSeeTool(id, "list_pods") || !s.Policy().CanSeeTool(id, "list_nodes") {
		t.Fatal("reloaded policy not in force")
	}

	// A broken edit keeps the last good policy.
	write("version: 1\nroles:\n  r: {tools: [list_nodes], typo: true}\n")
	if _, err := s.Reload(); err == nil {
		t.Fatal("Reload of invalid file succeeded")
	}
	if !s.Policy().CanSeeTool(id, "list_nodes") {
		t.Fatal("invalid reload replaced the last good policy")
	}

	// A missing file at startup is an error.
	if _, err := NewStore(filepath.Join(t.TempDir(), "missing.yaml"), logger); err == nil {
		t.Fatal("NewStore with missing file succeeded")
	}
}
