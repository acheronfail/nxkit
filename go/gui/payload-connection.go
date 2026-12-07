package gui

import (
	"fmt"
	"time"

	"github.com/google/gousb"
)

func watchPayloadConnection(stop <-chan struct{}, onChanged func(string)) {
	usb, err := newPayloadUSBContext()
	if err != nil {
		onChanged(payloadConnectionText(false, err))
		return
	}
	defer usb.Close()

	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var lastStatus string
	for {
		detected := false
		_, err := usb.OpenDevices(func(desc *gousb.DeviceDesc) bool {
			if desc.Vendor == 0x0955 && desc.Product == 0x7321 {
				detected = true
			}
			return false // Inspect USB descriptors without opening a device.
		})
		status := payloadConnectionText(detected, err)
		if status != lastStatus {
			lastStatus = status
			onChanged(status)
		}

		select {
		case <-stop:
			return
		case <-ticker.C:
		}
	}
}

func newPayloadUSBContext() (usb *gousb.Context, err error) {
	// gousb raises initialization errors as panics.
	defer func() {
		if failure := recover(); failure != nil {
			err = fmt.Errorf("USB initialization: %v", failure)
		}
	}()
	return gousb.NewContext(), nil
}

func payloadConnectionText(detected bool, err error) string {
	switch {
	case detected:
		return "Switch detected in RCM"
	case err != nil:
		return "USB connection status unavailable"
	default:
		return "Connect a Switch in RCM over USB"
	}
}
