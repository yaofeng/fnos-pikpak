// Package credentials keeps the non-secret profile (server URL) in a 0600
// JSON file and the device token in the OS secret store (Keychain / Credential
// Manager). The token never touches the config file.
package credentials

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"

	"github.com/zalando/go-keyring"
)

var (
	ErrNotConfigured = errors.New("credentials: not configured")
	ErrNotFound      = errors.New("credentials: not found")
)

type SecretStore interface {
	Get(service, account string) (string, error)
	Set(service, account, secret string) error
	Delete(service, account string) error
}

// KeyringStore stores secrets in the operating system keychain.
type KeyringStore struct {
	Service string
}

func NewKeyringStore(service string) *KeyringStore {
	return &KeyringStore{Service: service}
}

func (k *KeyringStore) Get(service, account string) (string, error) {
	value, err := keyring.Get(service, account)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", ErrNotFound
	}
	return value, err
}

func (k *KeyringStore) Set(service, account, secret string) error {
	return keyring.Set(service, account, secret)
}

func (k *KeyringStore) Delete(service, account string) error {
	err := keyring.Delete(service, account)
	if errors.Is(err, keyring.ErrNotFound) {
		return ErrNotFound
	}
	return err
}

// MemStore is an in-memory SecretStore for tests.
type MemStore struct {
	mu sync.Mutex
	m  map[string]string
}

func NewMemStore() *MemStore {
	return &MemStore{m: make(map[string]string)}
}

func (m *MemStore) key(service, account string) string {
	return service + "\x00" + account
}

func (m *MemStore) Get(service, account string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.m[m.key(service, account)]
	if !ok {
		return "", ErrNotFound
	}
	return v, nil
}

func (m *MemStore) Set(service, account, secret string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.m[m.key(service, account)] = secret
	return nil
}

func (m *MemStore) Delete(service, account string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.m, m.key(service, account))
	return nil
}

type configFile struct {
	ServerURL string `json:"server_url"`
}

// Store keeps one active profile: server URL in config.json, token in the
// secret store under account "server:<server URL>".
type Store struct {
	secrets    SecretStore
	configPath string
	service    string
}

func NewStore(secrets SecretStore, configPath, service string) *Store {
	return &Store{secrets: secrets, configPath: configPath, service: service}
}

func (s *Store) account(serverURL string) string {
	return "server:" + serverURL
}

func (s *Store) readServerURL() (string, error) {
	raw, err := os.ReadFile(s.configPath)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var cfg configFile
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return "", err
	}
	return cfg.ServerURL, nil
}

// Load returns the active profile, or ErrNotConfigured when either the config
// or the secret is missing.
func (s *Store) Load() (serverURL, token string, err error) {
	serverURL, err = s.readServerURL()
	if err != nil {
		return "", "", err
	}
	if serverURL == "" {
		return "", "", ErrNotConfigured
	}
	token, err = s.secrets.Get(s.service, s.account(serverURL))
	if errors.Is(err, ErrNotFound) {
		return "", "", ErrNotConfigured
	}
	if err != nil {
		return "", "", err
	}
	return serverURL, token, nil
}

// Save writes the secret first and the config second, so a failed keyring
// write leaves the old profile untouched.
func (s *Store) Save(serverURL, token string) error {
	oldURL, _ := s.readServerURL()
	if err := s.secrets.Set(s.service, s.account(serverURL), token); err != nil {
		return err
	}
	if err := writeConfig(s.configPath, serverURL); err != nil {
		_ = s.secrets.Delete(s.service, s.account(serverURL))
		return err
	}
	if oldURL != "" && oldURL != serverURL {
		_ = s.secrets.Delete(s.service, s.account(oldURL))
	}
	return nil
}

// Clear removes the active profile and its secret.
func (s *Store) Clear() error {
	oldURL, _ := s.readServerURL()
	if oldURL != "" {
		if err := s.secrets.Delete(s.service, s.account(oldURL)); err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
	}
	if err := os.Remove(s.configPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func writeConfig(path, serverURL string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(configFile{ServerURL: serverURL})
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}
