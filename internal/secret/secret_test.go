package secret

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret.key")
	box, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatalf("key file mode is %v", info.Mode())
	}
	sealed := box.Seal("a.token", "hunter2")
	if !Sealed(sealed) || strings.Contains(sealed, "hunter2") {
		t.Fatalf("not sealed: %q", sealed)
	}
	if box.Seal("a.token", sealed) != sealed {
		t.Fatal("sealing twice changed the value")
	}
	if box.Seal("a.token", "hunter2") == sealed {
		t.Fatal("nonce was reused")
	}

	again, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if plain, err := again.Open("a.token", sealed); err != nil || plain != "hunter2" {
		t.Fatalf("Open = %q, %v", plain, err)
	}
	if _, err := again.Open("b.token", sealed); err == nil {
		t.Fatal("a value opened under another column")
	}
	if _, err := again.Open("a.token", "hunter2"); err == nil {
		t.Fatal("a plain value was accepted")
	}
	other, _ := Load(filepath.Join(t.TempDir(), "other.key"))
	if _, err := other.Open("a.token", sealed); err == nil {
		t.Fatal("a value opened with another key")
	}
}

func TestLoadRejectsDamagedKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret.key")
	if err := os.WriteFile(path, []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("a truncated key was accepted")
	}
}
