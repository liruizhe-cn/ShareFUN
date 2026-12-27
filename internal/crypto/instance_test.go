package crypto

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestPreserveInstanceKey(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, ".instance.key")
	if _, err := OpenInstanceKey(dir); err != nil {
		t.Fatal(err)
	}
	orig, err := os.ReadFile(p)
	if err != nil || len(orig) != 32 {
		t.Fatal("fresh key")
	}
	if _, err := CreateKeyBox(dir); err == nil {
		t.Fatal("key replaced")
	}
	if _, err := OpenInstanceKey(dir); err != nil {
		t.Fatal(err)
	}
	check, _ := os.ReadFile(p)
	if !bytes.Equal(check, orig) {
		t.Fatal("key changed")
	}
	if err := os.WriteFile(p, orig[:31], 0600); err != nil {
		t.Fatal(err)
	}
	for _, fn := range []func(string) (*KeyBox, error){LoadKeyBox, OpenInstanceKey} {
		if _, err := fn(dir); err == nil {
			t.Fatal("accepted invalid key")
		}
		check, _ = os.ReadFile(p)
		if !bytes.Equal(check, orig[:31]) {
			t.Fatal("modified invalid key")
		}
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sharefun.db"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenInstanceKey(dir); err == nil {
		t.Fatal("key created over existing metadata")
	}
}
