package httpapi

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

func TestBackupEnvelopeRoundTrip(t *testing.T) {
	doc := backupDocument{Format: backupCryptoFormat, AppVersion: "2.2.0",
		Settings:       map[string]string{"language": "en"},
		ShareFavorites: []backupShareFavorite{{ShareID: "s1", Title: "t", PassCode: "1234"}}}
	env, err := encryptBackupDoc("correct horse battery", doc)
	if err != nil {
		t.Fatal(err)
	}
	if env.Format != 2 || !env.Encrypted || env.KDF != "pbkdf2-sha256" || env.Iterations != 600000 {
		t.Fatalf("bad envelope header: %+v", env)
	}
	got, err := decryptBackupEnvelope(env, "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if got.AppVersion != "2.2.0" || got.Settings["language"] != "en" || got.ShareFavorites[0].PassCode != "1234" {
		t.Fatalf("round trip lost data: %+v", got)
	}
}

func TestBackupEnvelopeWrongPassphrase(t *testing.T) {
	env, _ := encryptBackupDoc("correct horse battery", backupDocument{Format: 2})
	if _, err := decryptBackupEnvelope(env, "wrong passphrase!"); !errors.Is(err, errBackupPassphrase) {
		t.Fatalf("want errBackupPassphrase, got %v", err)
	}
}

func TestBackupEnvelopeTampered(t *testing.T) {
	env, _ := encryptBackupDoc("correct horse battery", backupDocument{Format: 2})
	raw, _ := base64.StdEncoding.DecodeString(env.Ciphertext)
	raw[0] ^= 0xff
	env.Ciphertext = base64.StdEncoding.EncodeToString(raw)
	if _, err := decryptBackupEnvelope(env, "correct horse battery"); !errors.Is(err, errBackupPassphrase) {
		t.Fatalf("tampering must fail GCM open, got %v", err)
	}
}

func TestBackupEnvelopeRejectsBadHeader(t *testing.T) {
	good, _ := encryptBackupDoc("correct horse battery", backupDocument{Format: 2})
	cases := []backupEnvelope{good, good, good, good}
	cases[0].KDF = "md5"
	cases[1].Format = 3
	cases[2].Salt = "not-base64"
	cases[3].Iterations = 1
	for i, env := range cases {
		if _, err := decryptBackupEnvelope(env, "correct horse battery"); !errors.Is(err, errBackupEnvelope) {
			t.Fatalf("case %d: want errBackupEnvelope, got %v", i, err)
		}
	}
}

func TestBackupEncryptRejectsShortPassphrase(t *testing.T) {
	if _, err := encryptBackupDoc("1234567", backupDocument{Format: 2}); !errors.Is(err, errBackupPassphrase) {
		t.Fatalf("want errBackupPassphrase, got %v", err)
	}
}

func TestValidBackupPassphrase(t *testing.T) {
	if validBackupPassphrase("1234567") || !validBackupPassphrase("12345678") || validBackupPassphrase(strings.Repeat("x", 201)) {
		t.Fatal("length bounds are 8..200")
	}
}
