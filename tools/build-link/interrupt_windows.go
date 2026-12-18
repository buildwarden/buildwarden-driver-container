package main

import "os"

// interrupt stops warden; Windows has no signal to send it, and warden clean
// removes what the build left.
func interrupt(p *os.Process) error { return p.Kill() }
