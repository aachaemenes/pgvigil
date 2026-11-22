// A fixture for TestFindUsers: the tests that reach the variable PGVIGIL_X, directly, through a helper, through a
// closure or through a constant; a comment that names it reaches nothing.
package live

import (
	"os"
	"testing"
)

const name = "PGVIGIL_X"

func dsn() string { return os.Getenv("PGVIGIL_X") }

func conn(t *testing.T) string { t.Helper(); return dsn() }

func TestDirect(t *testing.T) { _ = os.Getenv("PGVIGIL_X") }

func TestViaHelper(t *testing.T) { _ = conn(t) }

func TestViaClosure(t *testing.T) { t.Run("one", func(t *testing.T) { _ = dsn() }) }

func TestViaConst(t *testing.T) { _ = os.Getenv(name) }

func TestNone(t *testing.T) { _ = os.Getenv("PGVIGIL_Y") }

// TestCommentOnly says PGVIGIL_X in its comment only.
func TestCommentOnly(t *testing.T) {}
