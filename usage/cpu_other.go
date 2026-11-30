//go:build !unix && !windows

package usage

import "time"

func cpuTime() time.Duration { return 0 }
