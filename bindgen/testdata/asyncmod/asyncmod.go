// Package asyncmod has functions and methods that take a context.Context: they get _async
// variants.
package asyncmod

import (
	"context"
	"errors"
	"strings"
	"time"
)

// Client reads registers.
type Client struct {
	Name string
}

// Read reads n registers from addr, or fails once ctx is done.
func (c *Client) Read(ctx context.Context, addr uint16, n int) ([]uint16, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	regs := make([]uint16, n)
	for i := range regs {
		regs[i] = addr + uint16(i)
	}
	return regs, nil
}

// Wait waits for d, or until ctx is done.
func Wait(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// WaitAsync is named as the _async variant of Wait would be: it keeps its name.
func WaitAsync() int { return 1 }

// Ping returns once ctx is done.
func Ping(ctx context.Context) { <-ctx.Done() }

// Join takes the context after another parameter, and returns two values.
func Join(parts []string, ctx context.Context) (string, int) {
	return strings.Join(parts, ","), len(parts)
}

// Each calls f with 0, 1, ... until it returns false or ctx is done.
func Each(ctx context.Context, f func(int) bool) {
	for i := 0; ctx.Err() == nil && f(i); i++ {
	}
}

// Fail fails.
func Fail(ctx context.Context) error { return errors.New("fail") }
