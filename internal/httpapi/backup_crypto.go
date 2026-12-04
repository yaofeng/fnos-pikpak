package httpapi

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf8"
)

// The encrypted full backup is a JSON envelope (format 2) that wraps the
// plain format 1 backupDocument. The passphrase never leaves the client.
const (
	backupCryptoFormat  = 2
	backupKDF           = "pbkdf2-sha256"
	backupIterations    = 600000
	backupSaltLen       = 16
	backupNonceLen      = 12
	backupMinPassphrase = 8
	backupMaxPassphrase = 200

	backupKeyLen = 32 // AES-256

	// restore accepts a foreign envelope only within this iteration range: a
	// lower count weakens the KDF, a higher one would let a crafted file make
	// the server burn unbounded CPU.
	backupMinIterations = 1000
	backupMaxIterations = 10000000
)

type backupEnvelope struct {
	Format     int    `json:"format"`
	Encrypted  bool   `json:"encrypted"`
	KDF        string `json:"kdf"`
	Iterations int    `json:"iterations"`
	Salt       string `json:"salt"`
	Nonce      string `json:"nonce"`
	Ciphertext string `json:"ciphertext"`
}

// errBackupPassphrase covers a wrong passphrase and a tampered file alike: AES-
// GCM authenticates before it decrypts and reports both as one open failure, so
// separating them would require a plaintext marker an attacker could forge.
var (
	errBackupPassphrase = errors.New("backup passphrase is wrong or the file is damaged")
	errBackupEnvelope   = errors.New("not a valid encrypted backup")
)

// validBackupPassphrase bounds the passphrase users type, counted in characters
// so a CJK passphrase is measured the way it reads.
func validBackupPassphrase(s string) bool {
	n := utf8.RuneCountInString(s)
	return n >= backupMinPassphrase && n <= backupMaxPassphrase
}

// encryptBackupDoc seals doc into a self-describing envelope. The KDF
// parameters travel with the file so a later build can still open it.
func encryptBackupDoc(passphrase string, doc backupDocument) (backupEnvelope, error) {
	if !validBackupPassphrase(passphrase) {
		return backupEnvelope{}, errBackupPassphrase
	}
	plaintext, err := json.Marshal(doc)
	if err != nil {
		return backupEnvelope{}, fmt.Errorf("marshal backup document: %w", err)
	}
	salt := make([]byte, backupSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return backupEnvelope{}, fmt.Errorf("generate backup salt: %w", err)
	}
	nonce := make([]byte, backupNonceLen)
	if _, err := rand.Read(nonce); err != nil {
		return backupEnvelope{}, fmt.Errorf("generate backup nonce: %w", err)
	}
	aead, err := backupAEAD(passphrase, salt, backupIterations)
	if err != nil {
		return backupEnvelope{}, err
	}
	sealed := aead.Seal(nil, nonce, plaintext, nil)
	return backupEnvelope{
		Format:     backupCryptoFormat,
		Encrypted:  true,
		KDF:        backupKDF,
		Iterations: backupIterations,
		Salt:       base64.StdEncoding.EncodeToString(salt),
		Nonce:      base64.StdEncoding.EncodeToString(nonce),
		Ciphertext: base64.StdEncoding.EncodeToString(sealed),
	}, nil
}

// decryptBackupEnvelope validates the header first (errBackupEnvelope) and only
// then spends the KDF cost, so a malformed file fails fast and cheaply.
func decryptBackupEnvelope(env backupEnvelope, passphrase string) (backupDocument, error) {
	if env.Format != backupCryptoFormat || !env.Encrypted || env.KDF != backupKDF {
		return backupDocument{}, errBackupEnvelope
	}
	if env.Iterations < backupMinIterations || env.Iterations > backupMaxIterations {
		return backupDocument{}, errBackupEnvelope
	}
	salt, err := base64.StdEncoding.DecodeString(env.Salt)
	if err != nil || len(salt) != backupSaltLen {
		return backupDocument{}, errBackupEnvelope
	}
	nonce, err := base64.StdEncoding.DecodeString(env.Nonce)
	if err != nil || len(nonce) != backupNonceLen {
		return backupDocument{}, errBackupEnvelope
	}
	ciphertext, err := base64.StdEncoding.DecodeString(env.Ciphertext)
	if err != nil {
		return backupDocument{}, errBackupEnvelope
	}
	aead, err := backupAEAD(passphrase, salt, env.Iterations)
	if err != nil {
		return backupDocument{}, err
	}
	plaintext, err := aead.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return backupDocument{}, errBackupPassphrase
	}
	var doc backupDocument
	if err := json.Unmarshal(plaintext, &doc); err != nil {
		return backupDocument{}, errBackupEnvelope
	}
	return doc, nil
}

// backupAEAD derives the AES-256-GCM key for the given salt and iteration
// count.
func backupAEAD(passphrase string, salt []byte, iterations int) (cipher.AEAD, error) {
	key, err := pbkdf2.Key(sha256.New, passphrase, salt, iterations, backupKeyLen)
	if err != nil {
		return nil, fmt.Errorf("derive backup key: %w", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("create backup cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create backup GCM: %w", err)
	}
	return aead, nil
}
