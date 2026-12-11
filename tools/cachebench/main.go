// Command cachebench prints the cache v2 baseline as JSON: a fixed 500k-entry
// dataset, the p50/p95 of the current cache read/write paths, and the defects
// the later PRs are measured against. It is benchmark-only and is not part of
// the server binary.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"fnos-pikpak/internal/cachebench"
)

func main() {
	os.Exit(run())
}

// run keeps every temp directory's cleanup in a defer: os.Exit skips defers,
// so the exit codes are returned rather than raised inside the work.
func run() int {
	entries := flag.Int("entries", cachebench.DefaultEntries, "number of cached entries in the dataset")
	seed := flag.Int64("seed", cachebench.DefaultSeed, "deterministic dataset seed")
	dir := flag.String("dir", "", "directory for the benchmark database (default: a temporary directory)")
	out := flag.String("out", "", "also write the JSON report to this path")
	flag.Parse()

	workDir := *dir
	if workDir == "" {
		tmp, err := os.MkdirTemp("", "pikpak-cachebench-")
		if err != nil {
			fmt.Fprintln(os.Stderr, "cachebench:", err)
			return 1
		}
		workDir = tmp
		defer func() { _ = os.RemoveAll(tmp) }()
	}

	report, err := cachebench.Run(workDir, *entries, *seed)
	if err != nil {
		fmt.Fprintln(os.Stderr, "cachebench:", err)
		return 1
	}

	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(report); err != nil {
		fmt.Fprintln(os.Stderr, "cachebench:", err)
		return 1
	}
	if *out == "" {
		return 0
	}
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		fmt.Fprintln(os.Stderr, "cachebench:", err)
		return 1
	}
	if err := os.WriteFile(*out, append(data, '\n'), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "cachebench:", err)
		return 1
	}
	return 0
}
