// Package plant is a fixture of TestGuardWalkerReadsPlants: it is never built. Each line below is a connect the
// guard's walker must find - a pgdsn.Connect taken as a value at package level, a watched package imported with '.',
// and the driver's own connect used outside internal/pgdsn.
package plant

import (
	"github.com/aachaemenes/pgvigil/internal/pgdsn"
	. "github.com/aachaemenes/pgvigil/internal/plans"
	"github.com/jackc/pgx/v5"
)

var connectLater = pgdsn.Connect

func open() {
	_ = pgx.ConnectConfig
}
