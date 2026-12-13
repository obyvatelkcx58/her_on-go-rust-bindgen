// Package chanmod has channels of each direction and of several element types.
package chanmod

import "time"

// Event happened at At.
type Event struct {
	Name string
	At   time.Time
}

// Count sends 1..n, then closes the channel.
func Count(n int) <-chan int {
	c := make(chan int)
	go func() {
		for i := 1; i <= n; i++ {
			c <- i
		}
		close(c)
	}()
	return c
}

// Echo sends what it receives from in.
func Echo(in <-chan string) <-chan string {
	out := make(chan string)
	go func() {
		for s := range in {
			out <- s
		}
		close(out)
	}()
	return out
}

// Fill sends n events on out.
func Fill(out chan<- *Event, n int) {
	for i := 0; i < n; i++ {
		out <- &Event{Name: "e"}
	}
}

// After is closed after d.
func After(d time.Duration) <-chan struct{} {
	c := make(chan struct{})
	time.AfterFunc(d, func() { close(c) })
	return c
}

// Pipe is a channel of both directions.
func Pipe() chan string { return make(chan string, 1) }

// Errors yields errors: Rust receives them, it cannot send them.
func Errors() <-chan error { return make(chan error) }

// Request is cancelled when Done is closed.
type Request struct {
	Done <-chan struct{}
}
