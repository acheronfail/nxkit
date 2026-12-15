#pragma once

#include "session_client.h"
#include "usb_bulk.h"

namespace nxkit {

class UsbClient : public SessionClient {
public:
    explicit UsbClient(UsbBulk& cable) : cable_(cable) {}

    bool available() const override { return cable_.available() && !failed_ && !gone_; }
    bool get(const std::string& path, const dbi::http::RequestRange* range, void* data,
             size_t capacity, dbi::http::HttpResponse& response) override;
    bool post(const std::string& path, std::string_view body, const char* contentType,
              const char* customHeader, std::string& reply, long& status) override;

private:
    bool exchange(std::string_view metadata, std::string_view body, void* data, size_t capacity,
                  dbi::http::HttpResponse& response);
    UsbBulk& cable_;
    bool failed_ = false;
};

}
