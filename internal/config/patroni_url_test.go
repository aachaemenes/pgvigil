package config

import (
	"strings"
	"testing"
)

// A patroni.url the block refuses is never printed as written: the config error goes to the start-up output and the
// service log. Where url.Parse refuses it, the words alone (its error quotes the string); where it parses, its scheme,
// host, port and path with no user part, no query and no fragment; where there is no '//' after its scheme, or an '@'
// stands after its host - a password written with a '/', a '?' or a '#' as it is ends the user part there, so the
// host, the port and the rest are the password's text - no part of it. Each refusal with a marked password holds none
// of it and gives its words.
func TestPatroniURLRefusalsHoldNoPassword(t *testing.T) {
	for _, c := range []struct {
		label, url string
		marks      []string
		words      string
	}{
		{"a port the parser refuses", "https://pgv:Pw0mark@pat1:80x8", []string{"Pw0mark"}, "patroni.url does not parse as a URL"},
		{"an escape the parser refuses", "https://pgv:Pw1mark@pat1:8008/%zz", []string{"Pw1mark"}, "patroni.url does not parse as a URL"},
		{"a scheme other than http or https", "ftp://pgv:Pw2mark@pat1:8008", []string{"Pw2mark"}, "the scheme must be http or https"},
		{"no host", "https://pgv:Pw3mark@:8008", []string{"Pw3mark"}, "names no host"},
		{"a user part", "https://pgv:Pw4mark@pat1:8008", []string{"Pw4mark"}, "a scheme, a host and a port only"},
		{"a query", "https://pat1:8008/?password=Pw5mark", []string{"Pw5mark"}, "a scheme, a host and a port only"},
		{"a fragment", "https://pat1:8008/#Pw6mark", []string{"Pw6mark"}, "a scheme, a host and a port only"},
		{"a password holding a '/' written as it is", "https://pgv:4417/Pw7mark@pat1:8008", []string{"4417", "Pw7mark"}, "the URL is not shown"},
		{"a password holding a '?' written as it is", "https://pgv:4418?Pw8mark@pat1:8008", []string{"4418", "Pw8mark"}, "the URL is not shown"},
		{"a password holding a '#' written as it is", "https://pgv:4419#Pw9mark@pat1:8008", []string{"4419", "Pw9mark"}, "the URL is not shown"},
		// no '//' after the scheme: url.Parse keeps the rest whole as the opaque part, which String() writes as it is
		{"no '//' after a scheme of its own", "patroni:Pw10mark@pat1:8008", []string{"Pw10mark"}, "no '//' after its scheme"},
		{"no '//' after https", "https:pgv:Pw11mark@pat1:8008", []string{"Pw11mark"}, "no '//' after its scheme"},
		// a token written as the user: Redacted() masks a password and keeps the user, so no user part is printed
		{"a token written as the user", "https://Pw12mark@pat1:8008", []string{"Pw12mark"}, "a scheme, a host and a port only"},
	} {
		err := (&Patroni{URL: c.url}).validate()
		if err == nil {
			t.Errorf("%s: %q accepted", c.label, c.url)
			continue
		}
		for _, m := range c.marks {
			if strings.Contains(err.Error(), m) {
				t.Errorf("%s: holds the password's %q: %q", c.label, m, err)
			}
		}
		if !strings.Contains(err.Error(), c.words) {
			t.Errorf("%s: %q does not give the words %q", c.label, err, c.words)
		}
	}
	for _, ok := range []string{"https://pat1:8008", "http://pat1:8008/patroni", "https://pat1:8008/cluster/"} {
		if err := (&Patroni{URL: ok}).validate(); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
}
