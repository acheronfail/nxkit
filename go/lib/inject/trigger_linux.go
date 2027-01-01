//go:build linux

package inject

/*
#include <errno.h>
#include <fcntl.h>
#include <linux/usbdevice_fs.h>
#include <stdlib.h>
#include <sys/ioctl.h>
#include <time.h>
#include <unistd.h>

// The RCM request intentionally has no normal response. Submitting an URB
// directly lets Linux send it without cancelling it after a short libusb
// control-transfer timeout.
static int nxkit_linux_rcm_trigger(const char *path, int *status, int *actual) {
	int fd = open(path, O_RDWR | O_CLOEXEC);
	if (fd < 0) return -errno;

	unsigned char request[8 + 0x7000] = {0};
	request[0] = 0x82; // device-to-host, standard request, interface recipient
	request[7] = 0x70; // wLength = 0x7000

	struct usbdevfs_urb urb = {0};
	urb.type = USBDEVFS_URB_TYPE_CONTROL;
	urb.endpoint = 0x80;
	urb.flags = USBDEVFS_URB_SHORT_NOT_OK;
	urb.buffer = request;
	urb.buffer_length = sizeof(request);
	if (ioctl(fd, USBDEVFS_SUBMITURB, &urb) < 0) {
		int err = errno;
		close(fd);
		return -err;
	}

	struct timespec pause = {.tv_nsec = 10000000}; // 10 ms
	for (int i = 0; i < 100; i++) {
		void *completed = NULL;
		if (ioctl(fd, USBDEVFS_REAPURBNDELAY, &completed) == 0) {
			*status = urb.status;
			*actual = urb.actual_length;
			close(fd);
			return completed == &urb ? 0 : -EIO;
		}
		if (errno == ENODEV) {
			close(fd);
			return 1;
		}
		if (errno != EAGAIN) {
			int err = errno;
			ioctl(fd, USBDEVFS_DISCARDURB, &urb);
			close(fd);
			return -err;
		}
		nanosleep(&pause, NULL);
	}

	// Keep the request buffer alive until the pending URB has been cancelled.
	ioctl(fd, USBDEVFS_DISCARDURB, &urb);
	close(fd);
	return 2;
}
*/
import "C"

import (
	"fmt"
	"syscall"
	"unsafe"

	"github.com/google/gousb"
)

func triggerVulnerability(dev *gousb.Device) error {
	path := fmt.Sprintf("/dev/bus/usb/%03d/%03d", dev.Desc.Bus, dev.Desc.Address)
	cpath := C.CString(path)
	defer C.free(unsafe.Pointer(cpath))
	var status, actual C.int
	result := C.nxkit_linux_rcm_trigger(cpath, &status, &actual)
	return rcmTriggerResult(int(result), int(status), int(actual))
}

func rcmTriggerResult(result, status, actual int) error {
	switch {
	case result == 1:
		fmt.Println("RCM device disconnected during trigger")
		return nil
	case result == 2:
		// The request has no normal response. A pending URB does not mean the
		// trigger failed: the Switch may already be booting the payload.
		fmt.Println("RCM trigger sent; no USB completion observed. Check the Switch for boot.")
		return nil
	case result < 0:
		return fmt.Errorf("RCM trigger failed: %w", syscall.Errno(-result))
	}
	fmt.Printf("RCM trigger: USB status %d, %d bytes received\n", status, actual)
	if status == 0 || status == -int(C.EPIPE) || status == -int(C.EREMOTEIO) {
		return fmt.Errorf("Switch responded to RCM trigger; payload did not start")
	}
	if status == -int(C.ESHUTDOWN) || status == -int(C.ENODEV) || status == -int(C.ECONNRESET) || status == -int(C.ENOENT) {
		return nil
	}
	return fmt.Errorf("RCM trigger failed with USB status %d", status)
}
