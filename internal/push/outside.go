//go:build !hubtest

package push

import "net/http"

func outside(g guard) http.RoundTripper { return g.transport() }
