#include "usb_bulk.h"

#include <array>
#include <cstdio>
#include <cstring>
#include <malloc.h>

namespace nxkit {
namespace {

constexpr u64 transferTimeout = 10000000000ULL;
constexpr u64 waitSlice = 100000000ULL;

struct Speed {
    UsbDeviceSpeed id;
    u16 usbVersion;
    u8 controlPacketSize;
    u16 bulkPacketSize;
};

constexpr std::array<Speed, 3> speeds{{
    {UsbDeviceSpeed_Full,  0x0110, 0x40, 0x40},
    {UsbDeviceSpeed_High,  0x0200, 0x40, 0x200},
    {UsbDeviceSpeed_Super, 0x0300, 0x09, 0x400},
}};

// USB 2.0 extension and SuperSpeed capability descriptors.
constexpr u8 bos[] = {
    0x05, 0x0f, 0x16, 0x00, 0x02,
    0x07, 0x10, 0x02, 0x02, 0x00, 0x00, 0x00,
    0x0a, 0x10, 0x03, 0x00, 0x0e, 0x00, 0x03, 0x00, 0x00, 0x00,
};

Result addEndpoints(UsbDsInterface* iface, const Speed& speed, u8 endpointIn, u8 endpointOut) {
    usb_interface_descriptor interface{};
    interface.bLength = USB_DT_INTERFACE_SIZE;
    interface.bDescriptorType = USB_DT_INTERFACE;
    interface.bInterfaceNumber = iface->interface_index;
    interface.bNumEndpoints = 2;
    interface.bInterfaceClass = USB_CLASS_VENDOR_SPEC;
    interface.bInterfaceSubClass = 0x4e;
    interface.bInterfaceProtocol = 0x58;
    Result rc = usbDsInterface_AppendConfigurationData(iface, speed.id, &interface, USB_DT_INTERFACE_SIZE);
    if (R_FAILED(rc)) return rc;

    for (auto address : {endpointIn, endpointOut}) {
        usb_endpoint_descriptor endpoint{};
        endpoint.bLength = USB_DT_ENDPOINT_SIZE;
        endpoint.bDescriptorType = USB_DT_ENDPOINT;
        endpoint.bEndpointAddress = address;
        endpoint.bmAttributes = USB_TRANSFER_TYPE_BULK;
        endpoint.wMaxPacketSize = speed.bulkPacketSize;
        rc = usbDsInterface_AppendConfigurationData(iface, speed.id, &endpoint, USB_DT_ENDPOINT_SIZE);
        if (R_FAILED(rc)) return rc;
        if (speed.id == UsbDeviceSpeed_Super) {
            usb_ss_endpoint_companion_descriptor companion{
                USB_DT_SS_ENDPOINT_COMPANION_SIZE, USB_DT_SS_ENDPOINT_COMPANION, 0x0f, 0, 0
            };
            rc = usbDsInterface_AppendConfigurationData(iface, speed.id, &companion, sizeof companion);
            if (R_FAILED(rc)) return rc;
        }
    }
    return 0;
}

}

UsbBulk::~UsbBulk() {
    if (initialized_) usbDsExit();
    free(buffer_);
}

Result UsbBulk::init() {
    Result rc = usbDsInitialize();
    if (R_FAILED(rc)) return rc;
    initialized_ = true;

    const u16 language = 0x0409;
    u8 manufacturer = 0, product = 0, serial = 0;
    rc = usbDsAddUsbLanguageStringDescriptor(nullptr, &language, 1);
    if (R_FAILED(rc)) return rc;
    rc = usbDsAddUsbStringDescriptor(&manufacturer, "NXKit");
    if (R_FAILED(rc)) return rc;
    rc = usbDsAddUsbStringDescriptor(&product, "NXKit Companion");
    if (R_FAILED(rc)) return rc;
    rc = usbDsAddUsbStringDescriptor(&serial, "NXKitCompanion");
    if (R_FAILED(rc)) return rc;
    for (const auto& speed : speeds) {
        usb_device_descriptor device{};
        device.bLength = USB_DT_DEVICE_SIZE;
        device.bDescriptorType = USB_DT_DEVICE;
        device.bcdUSB = speed.usbVersion;
        device.bMaxPacketSize0 = speed.controlPacketSize;
        device.idVendor = 0x057e;
        device.idProduct = 0x3000;
        device.bcdDevice = 0x0100;
        device.iManufacturer = manufacturer;
        device.iProduct = product;
        device.iSerialNumber = serial;
        device.bNumConfigurations = 1;
        rc = usbDsSetUsbDeviceDescriptor(speed.id, &device);
        if (R_FAILED(rc)) return rc;
    }
    rc = usbDsSetBinaryObjectStore(bos, sizeof bos);
    if (R_FAILED(rc)) return rc;
    // usbDsInitialize clears the device data before the descriptors are installed.

    UsbDsInterface* iface = nullptr;
    rc = usbDsRegisterInterface(&iface);
    if (R_FAILED(rc)) return rc;
    const u8 endpointOut = iface->interface_index + 1;
    const u8 endpointIn = USB_ENDPOINT_IN | endpointOut;
    for (const auto& speed : speeds) {
        rc = addEndpoints(iface, speed, endpointIn, endpointOut);
        if (R_FAILED(rc)) return rc;
    }
    rc = usbDsInterface_RegisterEndpoint(iface, &in_, endpointIn);
    if (R_FAILED(rc)) return rc;
    rc = usbDsInterface_RegisterEndpoint(iface, &out_, endpointOut);
    if (R_FAILED(rc)) return rc;
    buffer_ = memalign(0x1000, usbChunkSize);
    if (!buffer_) return MAKERESULT(Module_Libnx, LibnxError_OutOfMemory);
    rc = usbDsInterface_EnableInterface(iface);
    if (R_FAILED(rc)) return rc;
    return usbDsEnable();
}

bool UsbBulk::configured() const {
    UsbState state{};
    return available() && R_SUCCEEDED(usbDsGetState(&state)) && state == UsbState_Configured;
}

bool UsbBulk::fail(const char* message, Result rc) {
    error_ = message;
    if (R_FAILED(rc)) {
        char code[20];
        std::snprintf(code, sizeof code, " (0x%08x)", rc);
        error_ += code;
    }
    failed_ = true;
    return false;
}

bool UsbBulk::transfer(UsbDsEndpoint* endpoint, size_t size, u64 timeout) {
    if (!available() || !endpoint || !buffer_ || size == 0 || size > usbChunkSize) return false;

    u32 request = 0;
    Result rc = usbDsEndpoint_PostBufferAsync(endpoint, buffer_, size, &request);
    if (R_FAILED(rc)) return fail("Could not start the USB transfer", rc);
    const u64 clock = armGetSystemTick();
    while (true) {
        rc = eventWait(&endpoint->CompletionEvent, waitSlice);
        if (R_SUCCEEDED(rc)) break;
        // Do not wait out a full transfer timeout on a stalled goodbye.
        // Only sample B while idle, so jobs retain their own cancellation rules.
        if (wait_ == Wait::Disconnect || (wait_ == Wait::Idle && cancel_(context_))) {
            usbDsEndpoint_Cancel(endpoint);
            failed_ = true;
            return false;
        }
        if (R_VALUE(rc) != KERNELRESULT(TimedOut)) {
            usbDsEndpoint_Cancel(endpoint);
            return fail("Could not wait for the USB transfer", rc);
        }
        if (!configured()) {
            usbDsEndpoint_Cancel(endpoint);
            return fail("USB configuration was lost during the transfer");
        }
        if (armTicksToNs(armGetSystemTick() - clock) >= timeout) {
            usbDsEndpoint_Cancel(endpoint);
            return fail("USB transfer timed out");
        }
    }
    eventClear(&endpoint->CompletionEvent);

    UsbDsReportData report{};
    u32 requested = 0, transferred = 0;
    rc = usbDsEndpoint_GetReportData(endpoint, &report);
    if (R_FAILED(rc)) return fail("Could not get the USB transfer report", rc);
    rc = usbDsParseReportData(&report, request, &requested, &transferred);
    if (R_FAILED(rc)) return fail("USB endpoint reported a failed transfer", rc);
    if (requested != size || transferred != size) {
        char message[100];
        std::snprintf(message, sizeof message, "USB transferred %u bytes, expected %zu", transferred, size);
        return fail(message);
    }
    return true;
}

bool UsbBulk::read(void* data, size_t size) {
    if (!transfer(out_, size, transferTimeout)) return false;
    if (data) std::memcpy(data, buffer_, size);
    return true;
}

bool UsbBulk::write(const void* data, size_t size) {
    if (!available() || !buffer_ || size > usbChunkSize) return false;
    std::memcpy(buffer_, data, size);
    return transfer(in_, size, transferTimeout);
}

bool UsbBulk::waitForDesktop() {
    constexpr char greeting[] = "NXU1";
    if (!transfer(out_, sizeof greeting - 1, UINT64_MAX)) return false;
    if (std::memcmp(buffer_, greeting, sizeof greeting - 1) != 0) {
        return fail("USB received an unexpected desktop greeting");
    }
    return true;
}

}
