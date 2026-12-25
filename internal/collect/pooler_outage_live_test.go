package collect

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/pgdsn"
)

// TestPoolerOutageLive: through a real PgBouncer. PGVIGIL_POOLER_DOWN_DSN names a pooler whose server behind it is
// stopped, the login not in its auth_file, so each login needs the auth_query's server connection: three instance
// connects in a row each fail and each counts - the connect streak reads 1, 2 and 3 after them (so 'server
// unreachable' fires at the third), and none is pgvigil's refusal, whatever 08P01 the pooler answers with once its
// last server login failed. PGVIGIL_POOLER_REFUSE_DSN names the same pooler with its server up and a string that sends
// a startup parameter the pooler does not pass, PGVIGIL_POOLER_REFUSE_SETTING its name (search_path when unset;
// PgBouncer 1.26 passes search_path by default, so a run on it names one it does not, statement_timeout): one instance
// connect is pgvigil's refusal, its words naming that setting and saying whether the server behind the pooler is up is
// not known. Each runs alone where its variable is set.
func TestPoolerOutageLive(t *testing.T) {
	down, refuse := os.Getenv("PGVIGIL_POOLER_DOWN_DSN"), os.Getenv("PGVIGIL_POOLER_REFUSE_DSN")
	if down == "" && refuse == "" {
		t.Skip("PGVIGIL_POOLER_DOWN_DSN and PGVIGIL_POOLER_REFUSE_DSN not set: nothing of this test ran")
	}
	setting := os.Getenv("PGVIGIL_POOLER_REFUSE_SETTING")
	if setting == "" {
		setting = "search_path"
	}
	h := &Heartbeat{runs: map[[2]string]*runAgg{}, load: map[string]*loadAgg{}, streaks: map[[2]string]*streak{}}
	current.Store(h)
	defer current.Store(nil)
	if refuse != "" {
		t.Run("server up, a setting not passed", func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			conn, err := Connect(ctx, config.Instance{Name: "pooler-refuse", DSNRaw: refuse})
			if err == nil {
				_ = conn.Close(ctx)
				t.Fatalf("Connect opened a session through a pooler that does not pass %s", setting)
			}
			refused, _ := pgdsn.Refused(err)
			t.Logf("refused %v: %v", refused, err)
			if !refused || !strings.Contains(err.Error(), setting) || !strings.Contains(err.Error(), "whether the server behind it is up is not known") {
				t.Errorf("want pgvigil's refusal naming %s: %v", setting, err)
			}
		})
	}
	if down != "" {
		t.Run("server behind the pooler stopped", func(t *testing.T) {
			var got []int
			for i := range 3 {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				t0 := time.Now()
				conn, err := Connect(ctx, config.Instance{Name: "pooler-down", DSNRaw: down})
				cancel()
				if err == nil {
					_ = conn.Close(context.Background())
					t.Fatalf("connect %d opened a session though the server behind the pooler is stopped", i+1)
				}
				refused, _ := pgdsn.Refused(err)
				f := 0
				if s := h.streaks[[2]string{"pooler-down", connectStreak}]; s != nil {
					f = s.fails
				}
				t.Logf("connect %d: %.1f s, streak %d, refused %v: %v", i+1, time.Since(t0).Seconds(), f, refused, err)
				if refused {
					t.Errorf("connect %d read as pgvigil's refusal: %v", i+1, err)
				}
				got = append(got, f)
			}
			if !slices.Equal(got, []int{1, 2, 3}) {
				t.Errorf("the connect streak read %v after each connect - want [1 2 3]", got)
			}
		})
	}
}
