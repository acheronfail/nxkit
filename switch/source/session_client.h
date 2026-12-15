#pragma once

#include "open-dbi/http/http_source.h"

namespace nxkit {

class SessionClient : public dbi::http::HttpClient {
public:
    virtual bool post(const std::string& path, std::string_view body, const char* contentType,
                      const char* customHeader, std::string& reply, long& status) = 0;
    virtual bool available() const = 0;
    virtual std::unique_ptr<SessionClient> backgroundClient(std::atomic<bool>&) { return {}; }

    // Keep the final status and disconnect requests best-effort when B is pressed.
    void beginDisconnect() { disconnecting_ = true; }
    bool ended() const { return disconnecting_ || gone_; }

    void cancelRangesWhen(bool (*check)(void*), void* context) {
        cancel_ = check;
        cancelContext_ = context;
    }

protected:
    bool disconnecting_ = false;
    bool gone_ = false;

    bool rangeCanceled() const {
        return cancel_ && cancel_(cancelContext_);
    }

private:
    bool (*cancel_)(void*) = nullptr;
    void* cancelContext_ = nullptr;
};

}
