// Package ifacemod takes an interface: Rust cannot implement it, Go code of -ext does.
package ifacemod

import "strings"

// Greeter greets someone.
type Greeter interface {
	Greet(name string) (string, error)
}

// GreetAll joins the greetings of g for names.
func GreetAll(g Greeter, names ...string) (string, error) {
	var greetings []string
	for _, name := range names {
		s, err := g.Greet(name)
		if err != nil {
			return "", err
		}
		greetings = append(greetings, s)
	}
	return strings.Join(greetings, " "), nil
}
