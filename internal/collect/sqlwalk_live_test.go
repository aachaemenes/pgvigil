package collect

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/aachaemenes/pgvigil/internal/pgdsn"
)

// sqlText is one SQL text of the package's own source: its text, every place that holds it, and whether one of
// those places lies in a var declaration (a package's var block or a var statement in a function).
type sqlText struct {
	text    string
	places  []string
	fromVar bool
}

// TestCollectSQLTextsVarBlocks: the walk reads a SQL text wherever a var declaration holds it - as a call's argument,
// in a composite literal, in a multi-line var block or a var statement in a function - beside the plain string, and
// marks each as read from a var declaration. Store-free: a planted source in a folder of the test's own.
func TestCollectSQLTextsVarBlocks(t *testing.T) {
	dir := t.TempDir()
	src := "package x\n\nimport (\n\t\"fmt\"\n\t\"strings\"\n)\n\nvar (\n\tplain = \"SELECT 1 FROM pg_catalog.pg_class\"\n" +
		"\tinCall = strings.TrimSpace(\"SELECT 2 FROM pg_catalog.pg_proc\")\n" +
		"\tinList = []string{\"SELECT 3 FROM pg_catalog.pg_type\", \"not sql\"}\n)\n\n" +
		"func f() string {\n\tvar inFunc = fmt.Sprintf(\"SELECT %d FROM pg_catalog.pg_am\", 4)\n\treturn inFunc + plain + inCall + inList[0]\n}\n"
	if err := os.WriteFile(filepath.Join(dir, "x.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	texts, err := collectSQLTexts(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"SELECT 1 FROM pg_catalog.pg_class", "SELECT 2 FROM pg_catalog.pg_proc", "SELECT 3 FROM pg_catalog.pg_type", "SELECT %d FROM pg_catalog.pg_am"} {
		st, ok := texts[want]
		switch {
		case !ok:
			t.Errorf("the walk did not read %q from its var declaration", want)
		case !st.fromVar:
			t.Errorf("%q was read but not marked as read from a var declaration (places %v)", want, st.places)
		case len(st.places) != 1:
			t.Errorf("%q is listed at %d places, want its one: %v", want, len(st.places), st.places)
		}
	}
	if len(texts) != 4 {
		t.Errorf("the walk read %d texts, want the 4 planted SQL texts", len(texts))
	}
}

// sqlOpenRE is the opening of a text the walk takes as SQL (after leading blanks and comments).
var sqlOpenRE = regexp.MustCompile(`(?is)^(\s+|--[^\n]*\n|/\*.*?\*/)*(SELECT|WITH|SHOW|VALUES|TABLE)\b`)

// verbRE is a fmt verb of a text built at run time.
var verbRE = regexp.MustCompile(`%(\[[0-9]+\])?[-+# 0]*[0-9]*[sdqv]`)

// collectSQLTexts reads the package's non-test Go files in dir and returns every string literal, and every
// package-level string constant (concatenations of literals and of other such constants resolved), whose text opens
// as SQL; keyed by text, each with its places (file:line).
func collectSQLTexts(dir string) (map[string]*sqlText, error) {
	fset := token.NewFileSet()
	paths, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return nil, err
	}
	var files []*ast.File
	for _, p := range paths {
		if strings.HasSuffix(p, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, p, nil, 0)
		if err != nil {
			return nil, err
		}
		files = append(files, f)
	}
	// the package-level string constants, resolved over a few rounds (a constant may name another)
	consts := map[string]ast.Expr{}
	for _, f := range files {
		for _, d := range f.Decls {
			g, ok := d.(*ast.GenDecl)
			if !ok || g.Tok != token.CONST {
				continue
			}
			for _, s := range g.Specs {
				vs := s.(*ast.ValueSpec)
				for i, n := range vs.Names {
					if i < len(vs.Values) {
						consts[n.Name] = vs.Values[i]
					}
				}
			}
		}
	}
	var value func(e ast.Expr, depth int) (string, bool)
	value = func(e ast.Expr, depth int) (string, bool) {
		if depth > 20 {
			return "", false
		}
		switch x := e.(type) {
		case *ast.BasicLit:
			if x.Kind != token.STRING {
				return "", false
			}
			s, err := strconv.Unquote(x.Value)
			return s, err == nil
		case *ast.BinaryExpr:
			if x.Op != token.ADD {
				return "", false
			}
			a, ok1 := value(x.X, depth+1)
			b, ok2 := value(x.Y, depth+1)
			return a + b, ok1 && ok2
		case *ast.ParenExpr:
			return value(x.X, depth+1)
		case *ast.Ident:
			if c, ok := consts[x.Name]; ok {
				return value(c, depth+1)
			}
		}
		return "", false
	}
	// the spans of every var declaration (a package's var block, a var statement in a function)
	type span struct{ from, to token.Pos }
	var vars []span
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			if g, ok := n.(*ast.GenDecl); ok && g.Tok == token.VAR {
				vars = append(vars, span{g.Pos(), g.End()})
			}
			return true
		})
	}
	inVar := func(pos token.Pos) bool {
		for _, s := range vars {
			if pos >= s.from && pos < s.to {
				return true
			}
		}
		return false
	}
	out := map[string]*sqlText{}
	add := func(text string, pos token.Pos) {
		if !sqlOpenRE.MatchString(text) {
			return
		}
		p := fset.Position(pos)
		place := filepath.Base(p.Filename) + ":" + strconv.Itoa(p.Line)
		t, ok := out[text]
		if !ok {
			t = &sqlText{text: text}
			out[text] = t
		}
		if inVar(pos) {
			t.fromVar = true
		}
		for _, q := range t.places {
			if q == place {
				return // one place once: a declaration's value is met as the value and again as a literal inside it
			}
		}
		t.places = append(t.places, place)
	}
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.BinaryExpr:
				if s, ok := value(x, 0); ok {
					add(s, x.Pos())
					return false // its parts are this text's, not texts of their own
				}
			case *ast.BasicLit:
				if s, ok := value(x, 0); ok {
					add(s, x.Pos())
				}
			case *ast.ValueSpec:
				whole := len(x.Values) > 0
				for _, v := range x.Values {
					if s, ok := value(v, 0); ok {
						add(s, v.Pos())
					} else {
						whole = false
					}
				}
				// a value that is not one text (a call, a composite literal) is walked inside, so a SQL literal it
				// holds is read; a value that is one text is not walked again
				return !whole
			}
			return true
		})
	}
	return out, nil
}

// TestCollectSQLUnderFixedPathLive: every SQL text of the package (collectSQLTexts) is prepared - parsed and planned,
// never run - as the monitoring login PGVIGIL_SQLWALK_DSN names (on a server with every extension a collection reads
// put in where it can be), once under the login's own path and once under pgdsn.InstancePath. A text that prepares
// under the login's path and not under the fixed one is a FAIL: a name the fixed path no longer finds. A text that
// fails the same way under both is absent on this server (a version's view, an extension not put in) and is listed.
// A text built at run time is prepared with its verbs filled ('public' for a string, 1 for a number) and, where that
// does not parse or fails alike under both paths, listed by its places as not walked: a failure there can be the
// guess's own, so it is never counted absent.
func TestCollectSQLUnderFixedPathLive(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_SQLWALK_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_SQLWALK_DSN not set: nothing of this test ran")
	}
	texts, err := collectSQLTexts(".")
	if err != nil {
		t.Fatal(err)
	}
	if len(texts) < 50 {
		t.Fatalf("the walk read %d SQL texts: fewer than 50 means it read nothing it should", len(texts))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	cfg, err := pgdsn.Parse(dsn, "the row's dsn")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	conn, err := pgdsn.Connect(ctx, cfg)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(context.WithoutCancel(ctx)) })
	var server string
	_ = conn.QueryRow(ctx, `SELECT pg_catalog.current_setting('server_version')`).Scan(&server)
	n := 0
	prepare := func(path *string, text string) error {
		tx, err := conn.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
		if path != nil {
			if _, err := tx.Exec(ctx, `SELECT pg_catalog.set_config('search_path', $1, true)`, *path); err != nil {
				return err
			}
		}
		n++
		name := "sqlwalk_" + strconv.Itoa(n)
		_, err = conn.PgConn().Prepare(ctx, name, text, nil)
		if err == nil {
			_ = conn.PgConn().Deallocate(ctx, name)
		}
		return err
	}
	code := func(err error) string {
		var pe *pgconn.PgError
		if errors.As(err, &pe) {
			return pe.Code + " " + pe.Message
		}
		return err.Error()
	}
	fixed := pgdsn.InstancePath
	keys := make([]string, 0, len(texts))
	for k := range texts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var ok, absent, notWalked, failed int
	for _, k := range keys {
		st := texts[k]
		text := k
		filled := verbRE.MatchString(text)
		if filled {
			text = verbRE.ReplaceAllStringFunc(text, func(v string) string {
				if strings.HasSuffix(v, "d") {
					return "1"
				}
				return "public"
			})
		}
		where := strings.Join(st.places, ", ")
		eLogin := prepare(nil, text)
		eFixed := prepare(&fixed, text)
		switch {
		case eFixed == nil:
			ok++
		case eLogin == nil:
			failed++
			t.Errorf("FIXED PATH BREAKS %s: under the login's path it prepares, under %q: %s", where, fixed, code(eFixed))
		case strings.HasPrefix(code(eLogin), "42601") && strings.HasPrefix(code(eFixed), "42601"):
			// a syntax error either way: a text built at run time (its verbs filled by guess) or a literal that is
			// one part of such a text
			notWalked++
			t.Logf("NOT WALKED (built at run time, filled %v) %s: %s", filled, where, code(eLogin))
		case filled && code(eLogin) == code(eFixed):
			// it parses with its verbs filled, then fails alike on a name the guess made ('public' read as a
			// table, a column or a function): what the collection fills in was never prepared, so it is not walked,
			// never absent
			notWalked++
			t.Logf("NOT WALKED (built at run time, filled true, the guess names nothing here) %s: %s", where, code(eLogin))
		case code(eLogin) == code(eFixed):
			absent++
			t.Logf("ABSENT HERE %s: %s", where, code(eFixed))
		default:
			failed++
			t.Errorf("FIXED PATH CHANGES %s: under the login's path %s, under %q %s", where, code(eLogin), fixed, code(eFixed))
		}
	}
	var fromVar []string
	for _, k := range keys {
		if texts[k].fromVar {
			fromVar = append(fromVar, strings.Join(texts[k].places, ","))
		}
	}
	sort.Strings(fromVar)
	t.Logf("server %s: %d SQL texts walked - %d prepare under the fixed path, %d absent here (both paths alike), %d not walked (built at run time), %d broken by the fixed path", server, len(texts), ok, absent, notWalked, failed)
	t.Logf("SQL texts walked: %d read from a var declaration (a call's argument and a composite's element included): %s", len(fromVar), strings.Join(fromVar, " "))
}
