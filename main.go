package main

import (
	// The zone database travels with the binary. The published
	// container image installs no tzdata package, and a host without
	// one silently moves every meeting from Europe/Oslo to UTC —
	// the 09:00 morning meeting lands at 10:00.
	_ "time/tzdata"

	"github.com/inful/madhatter/cmd"
)

func main() {
	cmd.Execute()
}
