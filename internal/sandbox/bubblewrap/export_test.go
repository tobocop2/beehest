package bubblewrap

// WithHostFiles returns the enforcer that reads the socket table and the resolver file at the paths given, in place of the ones of the host.
func (e Enforcer) WithHostFiles(sockets, resolver string) Enforcer {
	e.sockets, e.resolver = sockets, resolver

	return e
}
