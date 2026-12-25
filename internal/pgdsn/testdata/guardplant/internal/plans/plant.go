// Package plans here is a fixture of TestGuardWalkerReadsPlants: it is never built. Inside package plans its own
// Connect is named bare: the value at package level and the call in open are each a use the guard's walker must find;
// the field, the method, the composite key and a local variable named Connect (in local) are not uses of it.
package plans

type door struct{ Connect func() }

type conn struct{}

func (conn) Connect() {}

var later = Connect

func open() {
	_, _ = Connect(nil, "", nil, "", "", 0)
	_ = door{Connect: nil}
	var c conn
	c.Connect()
}

func local() {
	Connect := func() {}
	Connect()
}
