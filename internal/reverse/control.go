package reverse

import "time"

// A reverse pipe's first Yamux stream reports pool admission and retirement.
const (
	Admitted       byte = 1
	Retiring       byte = 2
	ControlTimeout      = 8 * time.Second
)
