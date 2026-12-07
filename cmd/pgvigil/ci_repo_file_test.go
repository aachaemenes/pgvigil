package main

import (
	"os"
	"path/filepath"
	"testing"
)

// ciRepoFile reads a file of the repository by its path from the repository's root (this package's tests run in
// cmd/pgvigil, two folders below the root) and fails the test when the file cannot be read.
func ciRepoFile(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("%s: %v", rel, err)
	}
	return string(b)
}
