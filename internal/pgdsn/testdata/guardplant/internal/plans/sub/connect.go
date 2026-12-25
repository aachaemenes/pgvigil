// Package sub here is a fixture of TestGuardWalkerReadsPlants: it is never built. A package under internal/plans that
// is not package plans has a Connect of its own; its bare call is no use of plans' Connect.
package sub

func Connect() {}

func open() {
	Connect()
}
