#pragma once

#include <switch.h>
#include <cstddef>
#include <string>

namespace nxkit {

constexpr size_t usbChunkSize = 256 * 1024;

class UsbBulk {
public:
    enum class Wait { Transfer, Idle, Disconnect };
    UsbBulk(bool (*cancel)(void*), void* context) : cancel_(cancel), context_(context) {}
    ~UsbBulk();
    UsbBulk(const UsbBulk&) = delete;
    UsbBulk& operator=(const UsbBulk&) = delete;

    Result init();
    bool configured() const;
    bool available() const { return initialized_ && !failed_; }
    bool read(void* data, size_t size);
    bool write(const void* data, size_t size);
    bool waitForDesktop();
    void setWaitMode(Wait mode) { wait_ = mode; }
    const std::string& error() const { return error_; }

private:
    bool fail(const char* message, Result rc = 0);
    bool transfer(UsbDsEndpoint* endpoint, size_t size, u64 timeout);
    bool (*cancel_)(void*);
    void* context_;
    Wait wait_ = Wait::Idle;
    UsbDsEndpoint* in_ = nullptr;  // Switch to desktop
    UsbDsEndpoint* out_ = nullptr; // Desktop to Switch
    void* buffer_ = nullptr;
    bool initialized_ = false;
    bool failed_ = false;
    std::string error_;
};

}
