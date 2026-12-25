package mssqlopen

import (
	"errors"
	"strings"
	"testing"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// pgvigil's own refusal of a resource the server named (the token provider's) passes the third door as it is; ARMToken's
// token step is given in the token words for Azure Resource Manager with its AADSTS number alone, and its own sentences
// (a missing application id or tenant, the parse words) as they are.
func TestJudgeThirdDoorOwnWords(t *testing.T) {
	own := &ownWords{msg: `the server asked for a token for "https://vault.azure.net", which is not an Azure SQL resource (https://database.windows.net): refused`}
	if got := judge(own, nil, "sql1", 5555); got != error(own) {
		t.Errorf("pgvigil's own refusal: %v, want it as it is", got)
	}
	got := armWords(&tokenFailed{err: errors.New("ClientSecretCredential: AADSTS90002: Tenant 'W0tokmark' not found")})
	if want := config.EntraTokenWords("Azure Resource Manager", 90002); got.Error() != want || strings.Contains(got.Error(), "W0tokmark") {
		t.Errorf("ARMToken's token step: %q, want %q", got.Error(), want)
	}
	plain := errors.New("the failover group read needs the service principal's tenant: write the user id as <application id>@<tenant>")
	if got := armWords(plain); got != plain {
		t.Errorf("ARMToken's own sentence: %v, want it as it is", got)
	}
}
