#include "rcm_inject.h"
#include "rcm_payload.h"

#include <switch.h>

#include <algorithm>
#include <array>
#include <chrono>
#include <cstdio>
#include <cstring>
#include <memory>
#include <vector>

namespace nxkit {
namespace {

constexpr size_t maxPayloadSize = 4 * 1024 * 1024;
constexpr size_t blockSize = 0x1000;
constexpr auto triggerWait = std::chrono::milliseconds(500);

std::string error(const char* step, Result result) {
    char text[96];
    std::snprintf(text, sizeof text, "%s failed (0x%08x)", step, result);
    return text;
}

struct HostSession {
    UsbHsClientIfSession device{};
    UsbHsClientEpSession in{};
    UsbHsClientEpSession out{};
    alignas(blockSize) std::array<uint8_t, 0x7000> trigger{};
    bool initialized = false, acquired = false, inputOpened = false, outputOpened = false;
    ~HostSession() {
        if (outputOpened) usbHsEpClose(&out);
        if (inputOpened) usbHsEpClose(&in);
        if (acquired) usbHsIfClose(&device);
        if (initialized) usbHsExit();
    }
};

std::unique_ptr<HostSession> pendingTrigger;

Result submitTrigger(UsbHsClientIfSession& device, void* buffer) {
    const struct {
        u8 requestType;
        u8 request;
        u16 value;
        u16 index;
        u16 length;
        u64 address;
    } request{0x82, 0, 0, 0, 0x7000, reinterpret_cast<u64>(buffer)};
    serviceAssumeDomain(&device.s);
    return serviceDispatchIn(&device.s, 5, request);
}

bool rcmDevicePresent(UsbHsClientIfSession& device) {
    std::array<UsbHsInterface, 4> acquired{};
    s32 count = 0;
    if (R_FAILED(usbHsQueryAcquiredInterfaces(acquired.data(), sizeof acquired, &count))) return true;
    for (s32 i = 0; i < count && i < static_cast<s32>(acquired.size()); ++i) {
        if (acquired[i].inf.ID == device.ID) return true;
    }
    return false;
}

} // namespace

void pollRcmTrigger() {
    if (!pendingTrigger) return;
    auto& device = pendingTrigger->device;
    if (R_SUCCEEDED(eventWait(&device.eventCtrlXfer, 0))) {
        eventClear(&device.eventCtrlXfer);
        UsbHsXferReport report{};
        serviceAssumeDomain(&device.s);
        serviceDispatch(&device.s, 7,
            .buffer_attrs = {SfBufferAttr_HipcMapAlias | SfBufferAttr_Out},
            .buffers = {{&report, sizeof report}});
        pendingTrigger.reset();
    } else if (!rcmDevicePresent(device)) {
        pendingTrigger.reset();
    }
}

InjectResult injectRcmPayload(const std::string& path) {
    pollRcmTrigger();
    if (pendingTrigger)
        return {false, "The previous RCM trigger is still finishing. Try again shortly."};
    std::FILE* file = std::fopen(path.c_str(), "rb");
    if (!file) return {false, "Could not open the payload on this SD card."};
    if (std::fseek(file, 0, SEEK_END) != 0) {
        std::fclose(file);
        return {false, "Could not measure the payload."};
    }
    const long length = std::ftell(file);
    if (length <= 0 || static_cast<unsigned long>(length) > maxPayloadSize ||
        std::fseek(file, 0, SEEK_SET) != 0) {
        std::fclose(file);
        return {false, "Payload must be between 1 byte and 4 MiB."};
    }
    std::vector<uint8_t> bytes(static_cast<size_t>(length));
    const bool read = std::fread(bytes.data(), 1, bytes.size(), file) == bytes.size();
    std::fclose(file);
    if (!read) return {false, "Could not read the whole payload."};
    auto image = makeRcmImage(bytes);

    auto host = std::make_unique<HostSession>();
    Result rc = usbHsInitialize();
    if (R_FAILED(rc)) return {false, error("USB host", rc)};
    host->initialized = true;

    UsbHsInterfaceFilter filter{};
    filter.Flags = UsbHsInterfaceFilterFlags_idVendor | UsbHsInterfaceFilterFlags_idProduct;
    filter.idVendor = 0x0955;
    filter.idProduct = 0x7321;
    std::array<UsbHsInterface, 4> found{};
    s32 count = 0;
    rc = usbHsQueryAvailableInterfaces(&filter, found.data(), sizeof found, &count);
    if (R_FAILED(rc)) return {false, error("RCM device search", rc)};
    if (count <= 0) return {false, "No Switch in RCM found. Connect it with a USB host cable."};

    auto& info = found[0];
    rc = usbHsAcquireUsbIf(&host->device, &info);
    if (R_FAILED(rc)) return {false, error("RCM interface", rc)};
    host->acquired = true;

    usb_endpoint_descriptor* in = nullptr;
    for (auto& endpoint : host->device.inf.inf.input_endpoint_descs) {
        if (endpoint.bEndpointAddress == 0x81 && (endpoint.bmAttributes & USB_TRANSFER_TYPE_MASK) == 2) {
            in = &endpoint;
            break;
        }
    }
    if (!in) return {false, "RCM bulk input endpoint was not available."};
    rc = usbHsIfOpenUsbEp(&host->device, &host->in, 1, blockSize, in);
    if (R_FAILED(rc)) return {false, error("RCM input endpoint", rc)};
    host->inputOpened = true;
    alignas(blockSize) uint8_t deviceId[blockSize]{};
    u32 idLength = 0;
    // The boot ROM normally offers a 16-byte ID. Injection can proceed if this read fails.
    usbHsEpPostBuffer(&host->in, deviceId, 16, &idLength);

    usb_endpoint_descriptor* out = nullptr;
    for (auto& endpoint : host->device.inf.inf.output_endpoint_descs) {
        if (endpoint.bEndpointAddress == 0x01 && (endpoint.bmAttributes & USB_TRANSFER_TYPE_MASK) == 2) {
            out = &endpoint;
            break;
        }
    }
    if (!out) return {false, "RCM bulk output endpoint was not available."};
    rc = usbHsIfOpenUsbEp(&host->device, &host->out, 1, blockSize, out);
    if (R_FAILED(rc)) return {false, error("RCM output endpoint", rc)};
    host->outputOpened = true;

    alignas(blockSize) uint8_t block[blockSize];
    size_t blocks = 0;
    for (size_t offset = 0; offset < image.size(); offset += blockSize) {
        std::memcpy(block, image.data() + offset, blockSize);
        u32 transferred = 0;
        rc = usbHsEpPostBuffer(&host->out, block, blockSize, &transferred);
        if (R_FAILED(rc)) return {false, error("RCM payload transfer", rc)};
        if (transferred != blockSize) return {false, "RCM payload transfer was incomplete."};
        ++blocks;
    }
    if ((blocks & 1) == 0) {
        std::memset(block, 0, sizeof block);
        u32 transferred = 0;
        rc = usbHsEpPostBuffer(&host->out, block, blockSize, &transferred);
        if (R_FAILED(rc) || transferred != blockSize)
            return {false, "Could not switch the RCM receive buffer."};
    }

    if (hosversionBefore(2, 0, 0))
        return {false, "This system version cannot submit the RCM trigger asynchronously."};
    rc = submitTrigger(host->device, host->trigger.data());
    if (R_FAILED(rc)) return {false, error("RCM trigger", rc)};

    const auto deadline = std::chrono::steady_clock::now() + triggerWait;
    while (std::chrono::steady_clock::now() < deadline) {
        if (R_SUCCEEDED(eventWait(&host->device.eventCtrlXfer, 0))) {
            eventClear(&host->device.eventCtrlXfer);
            UsbHsXferReport report{};
            serviceAssumeDomain(&host->device.s);
            rc = serviceDispatch(&host->device.s, 7,
                .buffer_attrs = {SfBufferAttr_HipcMapAlias | SfBufferAttr_Out},
                .buffers = {{&report, sizeof report}});
            if (R_FAILED(rc)) return {false, error("RCM trigger result", rc)};
            if (R_SUCCEEDED(report.res))
                return {false, "RCM target responded to the trigger. It may be patched; check its screen."};
            return {true, "RCM trigger sent. Check the target Switch for the payload screen."};
        }
        if (!rcmDevicePresent(host->device))
            return {true, "RCM target disconnected after the trigger. Check its screen."};
        svcSleepThread(50000000);
    }
    // Keep the request buffer and session alive until USB completes or the target disappears.
    pendingTrigger = std::move(host);
    return {true, "RCM trigger sent. Check the target Switch for the payload screen."};
}

} // namespace nxkit
