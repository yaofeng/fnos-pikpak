//go:build race

package store

// raceBuild lets size/performance tests opt out of the race build, where
// modernc's pure-Go SQLite makes a 500k-row fixture dominate the package
// timeout without adding concurrency signal.
const raceBuild = true
