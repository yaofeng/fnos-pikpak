// Command signmanifest signs a release manifest with the Ed25519 seed in
// UPDATE_SIGNING_KEY and writes the base64 signature to -out. CI runs it only
// when the signing key secret is configured.
package main

import (
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"os"

	"fnos-pikpak/desktop/internal/update"
)

func main() {
	in := flag.String("in", "", "input manifest file")
	out := flag.String("out", "", "output signature file")
	flag.Parse()
	if *in == "" || *out == "" {
		fmt.Fprintln(os.Stderr, "usage: signmanifest -in latest.json -out latest.json.sig")
		os.Exit(2)
	}
	if err := run(*in, *out, os.Getenv("UPDATE_SIGNING_KEY")); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(in, out, seedHex string) error {
	if seedHex == "" {
		return errors.New("UPDATE_SIGNING_KEY is empty")
	}
	seed, err := update.ParseSeed(seedHex)
	if err != nil {
		return err
	}
	manifest, err := os.ReadFile(in)
	if err != nil {
		return err
	}
	sig, err := update.Sign(seed, manifest)
	if err != nil {
		return err
	}
	return os.WriteFile(out, []byte(base64.StdEncoding.EncodeToString(sig)), 0o644)
}
