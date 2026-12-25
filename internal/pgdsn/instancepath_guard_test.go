package pgdsn

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// serverConnect is one place the product opens a PostgreSQL connection through this package or plans.Connect: how
// many calls stand there, and the path its connection reads under.
type serverConnect struct {
	calls int
	why   string
}

const (
	whyInstance   = "a monitored server, pgvigil's own reads: ConnectInstance sends InstancePath and reads it back"
	whyRepository = "pgvigil's repository (or the demo's own cluster), not a monitored server"
	whyStatement  = "a monitored server where an application's statement is planned under the login's own path; " +
		"pgvigil's own reads there go through ReadPinned or a transaction pinned for itself alone (PinLocal)"
)

// serverConnects is every such place, keyed file:function:call. A connect added later, moved, or given another form
// is a difference this row names, so a connection to a monitored server cannot be opened without its path being
// decided here.
var serverConnects = map[string]serverConnect{
	"cmd/pgvigil/demo.go:runDemo:pgdsn.NewPool":                                {1, whyRepository},
	"cmd/pgvigil/rewrite.go:rewriteStored:pgdsn.Connect":                       {1, whyRepository},
	"cmd/pgvigil/storegate.go:serveReady:pgdsn.Connect":                        {1, whyRepository},
	"cmd/pgvigil/tag.go:runTag:pgdsn.Connect":                                  {1, whyRepository},
	"internal/alerts/alerts.go:pxpool:pgdsn.NewPool":                           {1, whyRepository},
	"internal/dbadash/run.go:OpenStore:pgdsn.NewPool":                          {1, whyRepository},
	"internal/demo/pgbin.go:StartCluster:pgdsn.Connect":                        {1, whyRepository},
	"internal/mcp/reader.go:CheckReader:pgdsn.Connect":                         {1, whyRepository},
	"internal/repo/repo.go:Open:pgdsn.NewPool":                                 {1, whyRepository},
	"internal/web/actions.go:NewActions:pgdsn.NewPool":                         {1, whyRepository},
	"internal/web/web.go:Open:pgdsn.NewPool":                                   {1, whyRepository},
	"internal/collect/pgbouncer.go:RunInstance:pgdsn.Connect":                  {1, "PgBouncer's admin console: SHOW commands, no catalog and no search_path"},
	"internal/collect/custom.go:customConnect:pgdsn.Connect":                   {1, "a DBA's own checks under the login's path, opened only while customUnderInstancePath is false; pgvigil's own read there (customRights) stays on the instance's connection"},
	"internal/plans/explain.go:Connect:pgdsn.Connect":                          {1, whyStatement + " (plans.Explain reads nothing of its own: SET LOCAL plan_cache_mode, PREPARE and EXPLAIN alone)"},
	"internal/advisor/advisor.go:Run:pgdsn.Connect":                            {1, whyStatement},
	"internal/actions/explain.go:ExplainAnalyze:plans.Connect":                 {2, whyStatement},
	"internal/collect/collect.go:Connect:pgdsn.ConnectInstance":                {1, whyInstance},
	"internal/collect/amcheck.go:amcheckOther:pgdsn.ConnectInstance":           {1, whyInstance},
	"internal/collect/extensions.go:extensionsReadOther:pgdsn.ConnectInstance": {1, whyInstance},
	"internal/collect/indexes.go:indexesReadOther:pgdsn.ConnectInstance":       {1, whyInstance},
	"internal/collect/roles.go:rolesReadOther:pgdsn.ConnectInstance":           {1, whyInstance},
	"internal/collect/schema.go:schemaReadOther:pgdsn.ConnectInstance":         {1, whyInstance},
	"internal/collect/tables.go:tablesReadOther:pgdsn.ConnectInstance":         {1, whyInstance},
	"internal/collect/vacuum.go:vacuumTablesReadOther:pgdsn.ConnectInstance":   {1, whyInstance},
	"internal/actions/actions.go:connect:pgdsn.ConnectInstance":                {1, whyInstance},
	"internal/web/actions.go:superusers:pgdsn.ConnectInstance":                 {1, whyInstance},
}

// TestEveryServerConnectIsListed walks every non-test Go file of the module and finds each call of pgdsn.Connect,
// pgdsn.NewPool, pgdsn.ConnectInstance and plans.Connect (by the import's own name in that file); the set found must
// equal serverConnects, call for call.
func TestEveryServerConnectIsListed(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	found, bad, err := findServerConnects(root)
	if err != nil {
		t.Fatal(err)
	}
	var diffs []string
	diffs = append(diffs, bad...)
	for k, n := range found {
		want, ok := serverConnects[k]
		switch {
		case !ok:
			diffs = append(diffs, "not listed: "+k+" ("+strconv.Itoa(n)+" call(s)): decide its path and list it")
		case want.calls != n:
			diffs = append(diffs, k+": "+strconv.Itoa(n)+" call(s), listed "+strconv.Itoa(want.calls))
		}
	}
	for k, want := range serverConnects {
		if _, ok := found[k]; !ok {
			diffs = append(diffs, "listed and not found: "+k+" ("+want.why+")")
		}
	}
	sort.Strings(diffs)
	for _, d := range diffs {
		t.Errorf("%s", d)
	}
	if len(diffs) > 0 {
		t.Logf("found %d connect places", len(found))
	}
}

// TestGuardWalkerReadsPlants: the walker over testdata/guardplant, a file that takes pgdsn.Connect as a value at
// package level, imports plans with '.', and uses the driver's ConnectConfig as a value: each is a finding.
func TestGuardWalkerReadsPlants(t *testing.T) {
	found, bad, err := findServerConnects(filepath.Join("testdata", "guardplant"))
	if err != nil {
		t.Fatal(err)
	}
	if found["plant.go:(package level):pgdsn.Connect"] != 1 {
		t.Errorf("a package-level pgdsn.Connect value not found: found %v", found)
	}
	for _, want := range []string{"plant.go: github.com/aachaemenes/pgvigil/internal/plans imported with '.'", "plant.go:open: github.com/jackc/pgx/v5.ConnectConfig outside internal/pgdsn"} {
		ok := false
		for _, b := range bad {
			if strings.HasPrefix(b, want) {
				ok = true
			}
		}
		if !ok {
			t.Errorf("no finding %q: findings %q", want, bad)
		}
	}
}

// findServerConnects walks the Go files under root (tests and testdata, vendor, node_modules and .git left out) and
// counts each use of a watched connect - a call or a value, in a function or at package level (keyed '(package
// level)') - keyed file:function:package.name. bad lists what it refuses: a watched package imported with '.' (its
// uses cannot be read), and a use of the driver's own connect outside internal/pgdsn.
func findServerConnects(root string) (map[string]int, []string, error) {
	var bad []string
	watched := map[string]map[string]bool{
		"github.com/aachaemenes/pgvigil/internal/pgdsn": {"Connect": true, "NewPool": true, "ConnectInstance": true},
		"github.com/aachaemenes/pgvigil/internal/plans": {"Connect": true},
	}
	driver := map[string]map[string]bool{
		"github.com/jackc/pgx/v5":         {"Connect": true, "ConnectConfig": true, "ConnectWithOptions": true},
		"github.com/jackc/pgx/v5/pgconn":  {"Connect": true, "ConnectConfig": true, "ConnectWithOptions": true},
		"github.com/jackc/pgx/v5/pgxpool": {"New": true, "NewWithConfig": true},
	}
	found := map[string]int{}
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "testdata", "vendor":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		inHelper := strings.HasPrefix(rel, "internal/pgdsn/")
		local := map[string]string{} // the file's name for a watched or driver package -> its import path
		for _, im := range f.Imports {
			p, _ := strconv.Unquote(im.Path.Value)
			if watched[p] == nil && driver[p] == nil {
				continue
			}
			name := p[strings.LastIndex(p, "/")+1:]
			if name == "v5" { // the module's major-version element: the package itself is pgx
				name = "pgx"
			}
			if im.Name != nil {
				name = im.Name.Name
			}
			if name == "." {
				bad = append(bad, rel+": "+p+" imported with '.': its uses cannot be read")
				continue
			}
			local[name] = p
		}
		if len(local) == 0 {
			return nil
		}
		for _, decl := range f.Decls {
			where := "(package level)"
			if fd, ok := decl.(*ast.FuncDecl); ok {
				where = fd.Name.Name
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				id, ok := sel.X.(*ast.Ident)
				if !ok {
					return true
				}
				p, ok := local[id.Name]
				if !ok {
					return true
				}
				pkg := p[strings.LastIndex(p, "/")+1:]
				switch {
				case watched[p][sel.Sel.Name]:
					found[rel+":"+where+":"+pkg+"."+sel.Sel.Name]++
				case driver[p][sel.Sel.Name] && !inHelper:
					bad = append(bad, rel+":"+where+": "+p+"."+sel.Sel.Name+" outside internal/pgdsn (connect through pgdsn)")
				}
				return true
			})
		}
		return nil
	})
	return found, bad, err
}
