// Package output writes the answers of the CLI, and remembers when one could not be written.
package output

import (
	"fmt"
	"io"
	"sync"
)

// Checked is where answers go. Several may write at once.
type Checked struct {
	mu  sync.Mutex
	to  io.Writer
	err error
}

// Check returns a writer that remembers its first error.
func Check(to io.Writer) *Checked { return &Checked{to: to} }

func (c *Checked) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n, err := c.to.Write(p)
	if err != nil {
		err = fmt.Errorf("the output could not be written: %w", err)
		if c.err == nil {
			c.err = err
		}
	}
	return n, err
}

// Err is what went wrong first, or nothing.
func (c *Checked) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}
