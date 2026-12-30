package pty

import "io"

// Session represents an interactive OS pseudo-terminal (Windows ConPTY or Linux /dev/ptmx).
type Session interface {
	io.ReadWriteCloser
	Resize(cols, rows uint16) error
	Wait() int
}
