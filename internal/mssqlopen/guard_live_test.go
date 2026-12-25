package mssqlopen

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	mssql "github.com/microsoft/go-mssqldb"
	"github.com/microsoft/go-mssqldb/msdsn"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// adoValue writes v as a key=value string's value: in double quotes, a '"' in it doubled, when it holds a ';' or a '"'.
func adoValue(v string) string {
	if !strings.ContainsAny(v, `;"`) {
		return v
	}
	return `"` + strings.ReplaceAll(v, `"`, `""`) + `"`
}

// The one connector wrapper against a real SQL Server (PGVIGIL_MSSQL_TEST_DSN, a sysadmin's string; skipped without
// it), through each opener a reader uses - Open, OpenDialer and OpenDialerCredentials: a wrong password (18456) and a
// database the server does not hold (4060, or 4063 as SQL Server 2017 and 2022 answer go-mssqldb's login) keep the
// server's words, which name only the user and the databases; a login a logon trigger refuses (17892, not kept) gives pgvigil's words with the number of the first of the
// server's errors that is not kept, the driver's error type kept. The login and the trigger are the row's own, dropped
// at its end.
func TestOpenersGuardLive(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_MSSQL_TEST_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_MSSQL_TEST_DSN not set")
	}
	cfg, err := msdsn.Parse(dsn)
	if err != nil {
		t.Fatal("PGVIGIL_MSSQL_TEST_DSN does not parse")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	key := fmt.Sprintf("%06d", time.Now().UnixNano()%1_000_000)
	base := fmt.Sprintf("server=%s;port=%d;TrustServerCertificate=true", cfg.Host, cfg.Port)
	sa, err := Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sa.Close() }()
	trg, trgPw := "pgv_trg_"+key, "Tq"+key+"x9Z!"
	for _, s := range []string{
		fmt.Sprintf("CREATE LOGIN [%s] WITH PASSWORD = N'%s', CHECK_POLICY = OFF", trg, trgPw),
		fmt.Sprintf("CREATE TRIGGER [%s] ON ALL SERVER FOR LOGON AS BEGIN IF ORIGINAL_LOGIN() = N'%s' ROLLBACK; END", trg, trg),
	} {
		if _, err := sa.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	t.Cleanup(func() {
		c, cc := context.WithTimeout(context.Background(), 30*time.Second)
		defer cc()
		_, _ = sa.ExecContext(c, fmt.Sprintf("DROP TRIGGER [%s] ON ALL SERVER", trg))
		_, _ = sa.ExecContext(c, fmt.Sprintf("DROP LOGIN [%s]", trg))
	})

	type opener struct {
		name string
		open func(user, password, rest string) (*sql.DB, error)
	}
	openers := []opener{
		{"Open", func(u, p, rest string) (*sql.DB, error) {
			return Open(base + ";user id=" + adoValue(u) + ";password=" + adoValue(p) + rest)
		}},
		{"OpenDialer", func(u, p, rest string) (*sql.DB, error) {
			return OpenDialer(base+";user id="+adoValue(u)+";password="+adoValue(p)+rest, nil)
		}},
		{"OpenDialerCredentials", func(u, p, rest string) (*sql.DB, error) {
			return OpenDialerCredentials(base+rest, u, p, nil)
		}},
	}
	ping := func(o opener, u, p, rest string) error {
		db, err := o.open(u, p, rest)
		if err != nil {
			return err
		}
		defer func() { _ = db.Close() }()
		return db.PingContext(ctx)
	}
	numbers := func(err error) []int32 {
		var me mssql.Error
		if !errors.As(err, &me) {
			return nil
		}
		if len(me.All) == 0 {
			return []int32{me.Number}
		}
		var ns []int32
		for _, e := range me.All {
			ns = append(ns, e.Number)
		}
		return ns
	}
	has := func(ns []int32, n int32) bool {
		for _, x := range ns {
			if x == n {
				return true
			}
		}
		return false
	}
	nodb := "nodb_" + key
	for _, o := range openers {
		err := ping(o, cfg.User, "Wrong"+key, "")
		t.Logf("%s, a wrong password: %v", o.name, err)
		if err == nil || !strings.Contains(err.Error(), "Login failed for user '"+cfg.User+"'") || !has(numbers(err), 18456) {
			t.Errorf("%s, a wrong password: want the server's 18456 words kept, got %v (numbers %v)", o.name, err, numbers(err))
		}
		err = ping(o, cfg.User, cfg.Password, ";database="+nodb)
		t.Logf("%s, a database the server does not hold: %v", o.name, err)
		if err == nil || !strings.Contains(err.Error(), `Cannot open database "`+nodb+`"`) || !has(numbers(err), 4060) && !has(numbers(err), 4063) {
			t.Errorf("%s, a database the server does not hold: want the server's 4060 or 4063 words kept, got %v (numbers %v)", o.name, err, numbers(err))
		}
		err = ping(o, trg, trgPw, "")
		t.Logf("%s, a logon trigger's refusal: %v", o.name, err)
		if err == nil {
			t.Errorf("%s, a logon trigger's refusal: no error", o.name)
			continue
		}
		// the number is the first of the server's errors that is not kept (17892, or another the server sent with it)
		s, ns := err.Error(), numbers(err)
		listed := map[int32]bool{18456: true, 4060: true, 4063: true, 18470: true, 18486: true, 18487: true, 18488: true}
		if strings.Contains(s, "Logon failed") || strings.Contains(s, "trigger") || !strings.Contains(s, config.MSSQLConnectWords()) ||
			len(ns) != 1 || listed[ns[0]] || !strings.Contains(s, fmt.Sprintf("(%d)", ns[0])) {
			t.Errorf("%s, a logon trigger's refusal: want pgvigil's words with one number that is not kept and no server's words, got %q (numbers %v)", o.name, s, ns)
		}
	}
}
