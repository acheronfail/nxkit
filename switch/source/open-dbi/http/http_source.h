#pragma once

#include "../io/content_source.h"
#include <string>
#include <string_view>

namespace dbi::http {

struct ByteRange { uint64_t first, last, total; };
bool parseContentRange(std::string_view header, ByteRange& out);

struct RequestRange {
    uint64_t first, last;
    std::string validator;
};
struct HttpResponse {
    long status = 0;
    size_t length = 0;
    std::string contentRange;
    std::string etag;
};

class HttpClient {
public:
    virtual ~HttpClient() = default;
    virtual bool get(const std::string& url, const RequestRange* range, void* data,
                     size_t capacity, HttpResponse& response) = 0;
};

class HttpFileSource : public io::ContentSource {
public:
    HttpFileSource(HttpClient& client, std::string url) : client_(client), url_(std::move(url)) {}
    bool probe();
    uint64_t size() const override { return size_; }
    uint64_t bytesReceived() const { return bytesReceived_; }
    size_t read(void* destination, uint64_t offset, size_t length) override;

private:
    HttpClient& client_;
    std::string url_;
    std::string validator_;
    uint64_t size_ = 0;
    uint64_t bytesReceived_ = 0;
    bool failed_ = false;
};

} // namespace dbi::http
