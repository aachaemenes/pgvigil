package pgdsn

import (
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// TestInstanceConnectErr: a connect a pooler refused with SQLSTATE 08P01 (a pooler that does not pass the search_path
// startup parameter answers so) is given in words that name what pgvigil sent and where the cause is written; any
// other failure is left as Connect gave it.
func TestInstanceConnectErr(t *testing.T) {
	refused := instanceConnectErr(fmt.Errorf("connect: %w", &connectRefused{err: &pgconn.PgError{Code: "08P01"}, code: "08P01"}))
	for _, want := range []string{"SQLSTATE 08P01", "search_path = 'pg_catalog, pg_temp' in the startup packet", "one the connection string sends itself", "the pooler's own log names which", "unsupported startup parameter"} {
		if refused == nil || !strings.Contains(refused.Error(), want) {
			t.Errorf("a connect refused with 08P01 reads %v, want it to hold %q", refused, want)
		}
	}
	other := fmt.Errorf("connect: %w", &pgconn.PgError{Code: "28P01"})
	if got := instanceConnectErr(other); got != other {
		t.Errorf("a connect refused with 28P01 reads %v, want it as Connect gave it", got)
	}
	plain := fmt.Errorf("dial tcp: connection refused")
	if got := instanceConnectErr(plain); got != plain {
		t.Errorf("a connect with no server error reads %v, want it as Connect gave it", got)
	}
}
