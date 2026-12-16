package switchlink

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/gousb"
)

const (
	companionVID      = 0x057e
	companionPID      = 0x3000
	companionClass    = 0xff
	companionSubclass = 0x4e
	companionProtocol = 0x58
)

func openUSBContext() (usb *gousb.Context, err error) {
	defer func() {
		if failure := recover(); failure != nil {
			err = fmt.Errorf("USB initialization failed (%v)", failure)
		}
	}()
	return gousb.NewContext(), nil
}

func StartUSB() (*Session, error) {
	s, mux, err := newSession()
	if err != nil {
		return nil, err
	}
	usb, err := openUSBContext()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.transport = "USB"
	s.usbCancel = cancel
	go s.watchUSB(ctx, usb, mux)
	return s, nil
}

func companionInterface(desc *gousb.DeviceDesc) (int, *gousb.InterfaceSetting) {
	if desc.Vendor != companionVID || desc.Product != companionPID {
		return 0, nil
	}
	for _, config := range desc.Configs {
		for _, iface := range config.Interfaces {
			for _, setting := range iface.AltSettings {
				endpoint := gousb.EndpointAddress(setting.Number + 1)
				in, hasIn := setting.Endpoints[0x80|endpoint]
				out, hasOut := setting.Endpoints[endpoint]
				if setting.Class == companionClass && setting.SubClass == companionSubclass &&
					setting.Protocol == companionProtocol && hasIn && hasOut &&
					in.TransferType == gousb.TransferTypeBulk && out.TransferType == gousb.TransferTypeBulk {
					return config.Number, &setting
				}
			}
		}
	}
	return 0, nil
}

func (s *Session) watchUSB(ctx context.Context, usb *gousb.Context, handler http.Handler) {
	defer usb.Close()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		foundSwitch, foundCompanion := false, false
		devices, err := usb.OpenDevices(func(desc *gousb.DeviceDesc) bool {
			foundSwitch = foundSwitch || (desc.Vendor == companionVID && desc.Product == companionPID)
			_, setting := companionInterface(desc)
			foundCompanion = foundCompanion || setting != nil
			return setting != nil
		})
		switch {
		case len(devices) > 1:
			s.setUSBIssue("More than one NXKit companion found. Connect one Switch at a time.")
		case len(devices) == 1:
			device := devices[0]
			s.useUSBDevice(ctx, device, handler)
		case err != nil:
			s.setUSBStatus(fmt.Sprintf("Could not open the Switch over USB (%v)", err),
				foundCompanion && errors.Is(err, gousb.ErrorAccess))
		case foundSwitch:
			s.setUSBIssue("A Switch USB device was found. Open NXKit Companion and press Y to expose its USB interface.")
		default:
			s.setUSBIssue("")
		}
		for _, device := range devices {
			device.Close()
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Session) setUSBIssue(message string) {
	s.setUSBStatus(message, false)
}

func (s *Session) setUSBStatus(message string, accessDenied bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed && (s.usbIssue != message || s.usbAccessDenied != accessDenied) {
		s.usbAccessDenied = accessDenied
		s.usbIssue = message
		if message != "" {
			s.note(message)
		}
	}
}

func (s *Session) useUSBDevice(ctx context.Context, device *gousb.Device, handler http.Handler) {
	number, setting := companionInterface(device.Desc)
	if setting == nil {
		return
	}
	config, err := device.Config(number)
	if err != nil {
		s.setUSBIssue(fmt.Sprintf("Could not open the NXKit USB configuration (%v)", err))
		return
	}
	defer config.Close()
	iface, err := config.Interface(setting.Number, setting.Alternate)
	if err != nil {
		s.setUSBIssue(fmt.Sprintf("Could not claim the NXKit USB interface (%v)", err))
		return
	}
	defer iface.Close()
	in, err := iface.InEndpoint(setting.Number + 1)
	if err != nil {
		s.setUSBIssue(fmt.Sprintf("Could not open the NXKit USB input endpoint (%v)", err))
		return
	}
	out, err := iface.OutEndpoint(setting.Number + 1)
	if err != nil {
		s.setUSBIssue(fmt.Sprintf("Could not open the NXKit USB output endpoint (%v)", err))
		return
	}
	s.setUSBIssue("")
	err = serveUSBCable(ctx, usbCable{read: in.ReadContext, write: out.WriteContext}, handler, s.pairCode)
	s.usbDisconnected(err)
}

func (s *Session) usbDisconnected(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		// Do not reopen the device after an intentional disconnect.
		s.usbCancel()
		return
	}
	if s.peer == "" && !s.job.Active() {
		return
	}
	s.note(fmt.Sprintf("USB connection ended (%v)", err))
	if s.job.Active() {
		s.job.State = "failed"
		s.job.Canceling = false
		s.job.Message = "USB disconnected before the Switch confirmed the result."
		s.closeJobFiles()
	}
	s.peer, s.lastSeen = "", time.Time{}
	s.device = Device{}
	s.folders = FolderListing{Revision: s.folders.Revision + 1}
	s.saves = SaveInventory{Revision: s.saves.Revision + 1}
	s.titles, s.catalogWarning = nil, ""
	s.artwork = titleArtwork{revision: s.artwork.revision + 1}
	s.catalogResult = s.catalogRequest + 1
	s.catalogRequest = s.catalogResult
}
