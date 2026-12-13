// Package cbmod takes funcs, which Rust passes as closures.
package cbmod

import "errors"

// Retry calls f until it returns a nil error or false, at most n times. Its error comes first,
// as in samber/lo.AttemptWhile: it may be nil.
func Retry(n int, f func(i int) (error, bool)) (int, error) {
	var err error
	for i := 0; i < n; i++ {
		var again bool
		if err, again = f(i); err == nil || !again {
			return i + 1, err
		}
	}
	return n, errors.Join(err, errors.New("cbmod: retries exhausted"))
}

// Check calls f, whose error is its last result: a Result.
func Check(f func() error) error { return f() }
