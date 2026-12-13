// Package lockmod has values that hold locks: copying one is a bug, which go vet reports.
package lockmod

import (
	"sync"
	"sync/atomic"
)

// Counter is safe for concurrent use.
type Counter struct {
	sync.Mutex
	// N is the count.
	N int
	// Guard is a lock of its own.
	Guard sync.RWMutex
	// Hits holds a lock too: atomic values must not be copied.
	Hits atomic.Int64
	// Pool holds locks by pointer only: a copy of the pointer is fine.
	Pool *sync.Pool
}

// Inc increments the counter.
func (c *Counter) Inc() {
	c.Lock()
	c.N++
	c.Unlock()
}

// Count takes the counter by value, a copy of its lock.
func Count(c Counter) int { return c.N }

// Reset takes the counter by pointer.
func Reset(c *Counter) { c.N = 0 }
