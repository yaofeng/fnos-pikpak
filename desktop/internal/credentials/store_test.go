package credentials

import (
	"errors"
	"os"
	"testing"
)

func TestStoreSaveLoadClear(t *testing.T) {
	secrets := NewMemStore()
	path := t.TempDir() + "/PikPak/config.json"
	s := NewStore(secrets, path, "top.hypnos.pikpak")
	if _, _, err := s.Load(); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("empty load err=%v", err)
	}
	if err := s.Save("http://nas:8788", "pkdt_token"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("config mode err=%v info=%v", err, info)
	}
	url, token, err := s.Load()
	if err != nil || url != "http://nas:8788" || token != "pkdt_token" {
		t.Fatalf("load=%q %q err=%v", url, token, err)
	}
	if err := s.Clear(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Load(); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("after clear err=%v", err)
	}
}

func TestStoreSaveNewServerDropsOldEntry(t *testing.T) {
	secrets := NewMemStore()
	s := NewStore(secrets, t.TempDir()+"/config.json", "top.hypnos.pikpak")
	if err := s.Save("http://a:8788", "tok-a"); err != nil {
		t.Fatal(err)
	}
	if err := s.Save("http://b:8788", "tok-b"); err != nil {
		t.Fatal(err)
	}
	url, token, err := s.Load()
	if err != nil || url != "http://b:8788" || token != "tok-b" {
		t.Fatalf("load=%q %q err=%v", url, token, err)
	}
	if _, err := secrets.Get("top.hypnos.pikpak", "server:http://a:8788"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("old secret kept: err=%v", err)
	}
}

type failingStore struct{}

func (failingStore) Get(string, string) (string, error) { return "", ErrNotFound }
func (failingStore) Set(string, string, string) error   { return errors.New("keychain locked") }
func (failingStore) Delete(string, string) error        { return nil }

func TestStoreSaveFailureKeepsOldProfile(t *testing.T) {
	secrets := NewMemStore()
	s := NewStore(secrets, t.TempDir()+"/config.json", "top.hypnos.pikpak")
	if err := s.Save("http://a:8788", "tok-a"); err != nil {
		t.Fatal(err)
	}
	s.secrets = failingStore{}
	if err := s.Save("http://b:8788", "tok-b"); err == nil {
		t.Fatal("expected keyring error")
	}
	s.secrets = secrets
	url, token, err := s.Load()
	if err != nil || url != "http://a:8788" || token != "tok-a" {
		t.Fatalf("old profile lost: %q %q %v", url, token, err)
	}
}
