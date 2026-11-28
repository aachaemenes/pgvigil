package web

import (
	"context"
	"testing"
)

// Admin > Instances' connection test fingerprints the platform on its own connection, whose LIKE patterns read as
// written only with standard_conforming_strings on: the connection's config sends it as a startup parameter, so a role or
// a database set to off reaches neither the fingerprint nor the list of collections that will not run.
func TestConnectionTestHoldsStandardConformingStrings(t *testing.T) {
	cfg, err := testConnConfig(context.Background(), "host=h port=5432 user=u dbname=d sslmode=disable", nil)
	if err != nil {
		t.Fatal(err)
	}
	if v := cfg.RuntimeParams["standard_conforming_strings"]; v != "on" {
		t.Errorf("the connection test's config sends standard_conforming_strings %q - want on as a startup parameter", v)
		return
	}
	t.Logf("CONNECTION TEST: green - the fingerprint's connection sends standard_conforming_strings on")
}
