package collect

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/platform"
	"github.com/jackc/pgx/v5"
)

// TestSubscriptionsReadByVersion: PostgreSQL 13 grants public no SELECT on pg_subscription.oid (its
// system_views.sql grants subdbid, subname, subowner, subenabled, subslotname and subpublications alone; 14 adds oid
// to the grant), so below 14 the subscriptions read names no oid of pg_subscription and joins it by subname; from 14
// it keeps the join by oid, with the parallel apply workers left out where pg_stat_subscription has leader_pid.
func TestSubscriptionsReadByVersion(t *testing.T) {
	cols := map[string]bool{"subid": true, "subname": true, "pid": true, "relid": true}
	for _, v := range []int{130000, 130023} {
		q := subscriptionsRead(v, cols)
		if strings.Contains(q, "sub.oid") || strings.Contains(q, "x.oid") {
			t.Errorf("%d: the read names an oid of pg_subscription, which 13 does not grant: %s", v, q)
		}
		if !strings.Contains(q, "x.subname = s.subname") {
			t.Errorf("%d: the read does not join pg_subscription by its name: %s", v, q)
		}
		if !strings.Contains(q, "databases hold a subscription named") {
			t.Errorf("%d: the read does not say in words when one name stands in several databases: %s", v, q)
		}
	}
	for _, v := range []int{140000, 160000, 180000} {
		c := map[string]bool{"subid": true, "subname": true, "pid": true, "relid": true, "leader_pid": v >= 160000}
		q := subscriptionsRead(v, c)
		if !strings.Contains(q, "JOIN pg_subscription sub ON sub.oid = s.subid") {
			t.Errorf("%d: the read does not keep its join by oid: %s", v, q)
		}
		if (v >= 160000) != strings.Contains(q, "s.leader_pid IS NULL") {
			t.Errorf("%d: the parallel apply workers' filter does not follow the view's leader_pid column: %s", v, q)
		}
	}
}

// TestSubscriptionsBelow14Live: on the PostgreSQL 13 server PGVIGIL_SUBS13_DSN names (a superuser's keyword string
// on a server of the run's own), two databases each holding a subscription of one name and the first a second
// subscription of a name of its own (made WITH (connect = false): no publisher is needed); the replication
// collection run as a login holding pg_monitor alone. Wanted: no failed read of the subscriptions; the name of one
// database shown with that database, its flag and its publications; each of the two of one name with no database and
// the words that say why, never a guessed database.
func TestSubscriptionsBelow14Live(t *testing.T) { subscriptionsLive(t, "PGVIGIL_SUBS13_DSN", true) }

// TestSubscriptionsFrom14Live: the same fixture on a PostgreSQL 14 or later server (PGVIGIL_SUBS14_DSN), where the
// read keeps its join by oid: each of the three with its own database, flag and publications, no note - the rows of
// today, unchanged.
func TestSubscriptionsFrom14Live(t *testing.T) { subscriptionsLive(t, "PGVIGIL_SUBS14_DSN", false) }

func subscriptionsLive(t *testing.T, env string, below14 bool) {
	dsn := os.Getenv(env)
	if dsn == "" {
		t.Skip(env + " not set: nothing of this test ran")
	}
	admin, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("%s: %v", env, err)
	}
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	key := hex.EncodeToString(b)
	dbA, dbB, mon, pw := "psa_"+key, "psb_"+key, "ps_mon_"+key, "ps"+key
	shared, own := "pcs_one_"+key, "pcs_two_"+key
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel) // registered first, so it runs after the teardown below
	exec := func(on string, stmts ...string) {
		t.Helper()
		cfg := admin.Copy()
		if on != "" {
			cfg.Database = on
		}
		conn, err := pgx.ConnectConfig(ctx, cfg)
		if err != nil {
			t.Fatalf("the lab's admin connect: %v", err)
		}
		defer func() { _ = conn.Close(ctx) }()
		for _, s := range stmts {
			if _, err := conn.Exec(ctx, s); err != nil {
				t.Fatalf("the lab: %s: %v", s, err)
			}
		}
	}
	var ver int
	{
		conn, err := pgx.ConnectConfig(ctx, admin)
		if err != nil {
			t.Fatalf("the lab's admin connect: %v", err)
		}
		err = conn.QueryRow(ctx, `SELECT current_setting('server_version_num')::int`).Scan(&ver)
		_ = conn.Close(ctx)
		if err != nil {
			t.Fatalf("the server's version: %v", err)
		}
	}
	if below14 && (ver < 130000 || ver >= 140000) {
		t.Fatalf("%s names a server of version %d: this row is for PostgreSQL 13", env, ver)
	}
	if !below14 && ver < 140000 {
		t.Fatalf("%s names a server of version %d: this row is for PostgreSQL 14 and later", env, ver)
	}
	exec("", fmt.Sprintf(`CREATE ROLE %s LOGIN PASSWORD '%s' IN ROLE pg_monitor`, mon, pw), `CREATE DATABASE `+dbA, `CREATE DATABASE `+dbB)
	sub := func(name string) string {
		return fmt.Sprintf(`CREATE SUBSCRIPTION %s CONNECTION 'dbname=nowhere' PUBLICATION p WITH (connect = false, enabled = false, create_slot = false, slot_name = NONE)`, name)
	}
	drop := func(name string) string {
		return fmt.Sprintf(`DROP SUBSCRIPTION IF EXISTS %s`, name)
	}
	t.Cleanup(func() {
		exec(dbA, drop(shared), drop(own))
		exec(dbB, drop(shared))
		exec("", `DROP DATABASE IF EXISTS `+dbA, `DROP DATABASE IF EXISTS `+dbB, `DROP ROLE IF EXISTS `+mon)
	})
	exec(dbA, sub(shared), sub(own))
	exec(dbB, sub(shared))

	in := config.Instance{Name: "pcsubs", DSNRaw: fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=disable", admin.Host, admin.Port, mon, pw, dbA)}
	conn, err := Connect(ctx, in)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	rows, err := replicationCollector{}.Run(ctx, conn, platform.Info{ServerVersionNum: ver})
	if err != nil {
		t.Fatalf("the replication collection failed as a whole: %v", err)
	}
	var mine []Row
	for _, r := range rows {
		if r["kind"] == "collector_error" {
			t.Errorf("a read failed: %v: %v", r["source"], r["message"])
		}
		if r["kind"] == "subscription" && strings.HasSuffix(fmt.Sprint(r["subname"]), key) {
			mine = append(mine, r)
			t.Logf("subscription %v: database %v, enabled %v, publications %v, note %v", r["subname"], r["datname"], r["enabled"], r["publications"], r["note"])
		}
	}
	if len(mine) != 3 {
		t.Fatalf("%d subscription row(s) of this row's three", len(mine))
	}
	seenDB := map[any]int{}
	defer func() {
		if !below14 && (seenDB[dbA] != 1 || seenDB[dbB] != 1) {
			t.Errorf("%s: its two rows read the databases %v - want %s once and %s once", shared, seenDB, dbA, dbB)
		}
	}()
	for _, r := range mine {
		if r["subname"] == shared {
			seenDB[r["datname"]]++
		}
		switch r["subname"] {
		case own:
			if r["datname"] != dbA || r["enabled"] != false || r["publications"] != "p" || r["note"] != nil {
				t.Errorf("%s: database %v, enabled %v, publications %v, note %v - want %s, false, p, no note", own, r["datname"], r["enabled"], r["publications"], r["note"], dbA)
			}
		case shared:
			if !below14 {
				if (r["datname"] != dbA && r["datname"] != dbB) || r["enabled"] != false || r["publications"] != "p" || r["note"] != nil {
					t.Errorf("%s: database %v, enabled %v, publications %v, note %v - want its own database, false, p, no note", shared, r["datname"], r["enabled"], r["publications"], r["note"])
				}
				continue
			}
			n, _ := r["note"].(string)
			if r["datname"] != nil || r["enabled"] != nil || r["publications"] != nil || !strings.Contains(n, "2 databases hold a subscription named "+shared) {
				t.Errorf("%s: database %v, enabled %v, publications %v, note %q - want no database, no flag, no publications and the words", shared, r["datname"], r["enabled"], r["publications"], n)
			}
		}
	}
}
