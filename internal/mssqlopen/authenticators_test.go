package mssqlopen

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/microsoft/go-mssqldb/integratedauth"
	"github.com/microsoft/go-mssqldb/msdsn"
)

// providerMissing says whether the driver's own lookup has no provider named a (its message for a name it does not
// hold, integratedauth/auth.go L50-55).
func providerMissing(a string) bool {
	_, err := integratedauth.GetIntegratedAuthenticator(msdsn.Config{Parameters: map[string]string{"authenticator": a}})
	return err != nil && err.Error() == "provider "+a+" not found"
}

// The authenticators the opener lets through are this build's own: each is one the driver's lookup finds (whatever
// else its provider then says of an empty configuration), a name in another case or one no package registers is
// one it does not find, and the module registers no provider beyond the three the list knows (ntlm, winsspi, krb5:
// every SetIntegratedAuthenticationProvider call under integratedauth).
func TestAuthenticatorsAreTheBuildsOwn(t *testing.T) {
	own := authenticators(runtime.GOOS)
	for _, a := range own {
		if providerMissing(a) {
			t.Errorf("authenticator %s: the driver has no such provider in this build", a)
		}
	}
	for _, a := range []string{"KRB5", "Ntlm", "W0mark", ""} {
		if !providerMissing(a) {
			t.Errorf("authenticator %q: the driver's lookup found it, so the list misses it", a)
		}
	}
	if runtime.GOOS != "windows" && !providerMissing("winsspi") {
		t.Error("winsspi: the driver's lookup found it off Windows, so the list misses it")
	}
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/microsoft/go-mssqldb").Output()
	if err != nil || strings.TrimSpace(string(out)) == "" {
		t.Fatalf("go list -m github.com/microsoft/go-mssqldb: %v", err)
	}
	reg := regexp.MustCompile(`SetIntegratedAuthenticationProvider\("([^"]+)"`)
	var registered []string
	root := filepath.Join(strings.TrimSpace(string(out)), "integratedauth")
	err = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, m := range reg.FindAllStringSubmatch(string(b), -1) {
			registered = append(registered, m[1])
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(registered)
	if want := []string{"krb5", "ntlm", "winsspi"}; !slices.Equal(registered, want) {
		t.Errorf("the module registers %q, the list knows %q: a provider was added or renamed", registered, want)
	}
	t.Logf("this build's authenticators %q; the module registers %q", own, registered)
}
