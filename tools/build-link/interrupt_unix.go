//go:build !windows

package main

import "os"

// interrupt asks warden to stop a build, as Ctrl-C does.
func interrupt(p *os.Process) error { return p.Signal(os.Interrupt) }
