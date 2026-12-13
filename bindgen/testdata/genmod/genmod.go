// Package genmod has generic types and functions: bound per instance.
package genmod

import (
	"errors"
	"time"
)

// Box holds a value.
type Box[T any] struct {
	Value T
}

// Get returns the value of b.
func (b *Box[T]) Get() T { return b.Value }

// Source yields values.
type Source[T any] interface {
	Next() (T, error)
}

// ErrDone ends a Source.
var ErrDone = errors.New("done")

// Counter is a Source of ints, up to Max.
type Counter struct {
	N, Max int
}

// Next returns the next count.
func (c *Counter) Next() (int, error) {
	if c.N >= c.Max {
		return 0, ErrDone
	}
	c.N++
	return c.N, nil
}

// IntBox boxes v: the API uses Box[int], which is bound.
func IntBox(v int) *Box[int] { return &Box[int]{Value: v} }

// Map applies f to each element of in.
func Map[T, U any](in []T, f func(T) U) []U {
	out := make([]U, 0, len(in))
	for _, v := range in {
		out = append(out, f(v))
	}
	return out
}

// First returns the first value of s.
func First[T any](s Source[T]) (T, error) { return s.Next() }

// Unused is generic and not instantiated: left out.
func Unused[T comparable](a, b T) bool { return a == b }

// Pair is generic and not instantiated: left out.
type Pair[K comparable, V any] struct {
	Key K
	Val V
}

// Timeout is not generic: Box[time.Duration] names time by its import.
func Timeout() time.Duration { return time.Second }
