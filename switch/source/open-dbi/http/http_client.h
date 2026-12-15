#pragma once

#include "session_client.h"

namespace dbi::http {

// Keeps a single libcurl handle so successive byte ranges can reuse a connection.
class CurlHttpClient : public nxkit::SessionClient {
public:
    explicit CurlHttpClient(long timeoutSeconds);
    ~CurlHttpClient() override;
    CurlHttpClient(const CurlHttpClient&) = delete;
    CurlHttpClient& operator=(const CurlHttpClient&) = delete;
    bool available() const override { return easy_ != nullptr && !gone_; }
    size_t sequentialReadSize() const override { return 4 * 1024 * 1024; }
    std::unique_ptr<nxkit::SessionClient> backgroundClient(std::atomic<bool>& stop) override;
    std::unique_ptr<HttpClient> prefetchClient(std::atomic<bool>& stop) override;
    bool get(const std::string& url, const RequestRange* range, void* data,
             size_t capacity, HttpResponse& response) override;

    bool post(const std::string& url, std::string_view body, const char* contentType,
              const char* customHeader, std::string& reply, long& status) override;

private:
    CurlHttpClient(long timeoutSeconds, bool initializeGlobal);
    bool request(const std::string& url, const RequestRange* range, std::string_view body,
                 const char* contentType, const char* customHeader, void* data,
                 size_t capacity, HttpResponse& response);
    void* easy_ = nullptr;
    std::atomic<bool>* stop_ = nullptr;
    long timeout_;
    bool initialized_ = false;
};

} // namespace dbi::http
