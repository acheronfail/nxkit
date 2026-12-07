#pragma once

#include "../io/content_source.h"
#include <array>
#include <atomic>
#include <chrono>
#include <memory>
#include <string>
#include <string_view>

namespace dbi::http {

struct ByteRange { uint64_t first, last, total; };
bool parseContentRange(std::string_view header, ByteRange& out);

struct RequestRange {
    uint64_t first, last;
    std::string validator;
    std::atomic<uint64_t>* received = nullptr;
};
struct HttpResponse {
    long status = 0;
    size_t length = 0;
    std::string contentRange;
    std::string etag;
    bool timedOut = false;
};

class HttpClient {
public:
    virtual ~HttpClient() = default;
    virtual bool get(const std::string& url, const RequestRange* range, void* data,
                     size_t capacity, HttpResponse& response) = 0;
    virtual size_t sequentialReadSize() const { return 0; }
    virtual std::unique_ptr<HttpClient> prefetchClient(std::atomic<bool>&) { return {}; }
};

class HttpFileSource : public io::ContentSource {
public:
    HttpFileSource(HttpClient& client, std::string url, bool copyMode = false);
    ~HttpFileSource() override;
    bool probe();
    uint64_t size() const override { return size_.load(std::memory_order_relaxed); }
    uint64_t bytesReceived() const { return bytesReceived_.load(std::memory_order_relaxed); }
    // Live payload traffic includes bytes from an unfinished or retried range.
    uint64_t transferBytesReceived() const { return transferBytesReceived_.load(std::memory_order_relaxed); }
    size_t fetchCount() const { return fetchCount_; }
    size_t rangeReaders() const { return rangeReaders_; }
    std::chrono::steady_clock::duration fetchTime() const { return fetchTime_; }
    std::chrono::steady_clock::duration fetchWaitTime() const { return fetchWaitTime_; }
    size_t read(void* destination, uint64_t offset, size_t length) override;
    size_t readSequential(void* destination, uint64_t offset, size_t length, uint64_t end) override;
    void cancelWaitWhen(bool (*check)(void*), void* context);
    void close() override;

private:
    using Clock = std::chrono::steady_clock;
    enum class FetchResult { Ok, Failed, TimedOut };
    struct Transfer {
        FetchResult result = FetchResult::Failed;
        Clock::duration elapsed{};
    };
    struct Prefetch;

    Transfer requestRange(HttpClient& client, void* data, uint64_t offset, size_t length);
    FetchResult record(Transfer transfer, size_t length);
    FetchResult recordBatch(Transfer transfer, size_t length);
    FetchResult fetchRange(void* data, uint64_t offset, size_t length);
    FetchResult loadBatch(Prefetch& worker);
    void startPrefetch(size_t capacity, size_t count);
    Prefetch* nextPrefetch() const;
    void queuePrefetch(uint64_t offset, uint64_t end, size_t batchSize);
    size_t nextBatchSize(uint64_t remaining, size_t limit) const;

    HttpClient& client_;
    std::string url_;
    std::string validator_;
    std::atomic<uint64_t> size_{0};
    std::atomic<uint64_t> bytesReceived_{0};
    std::atomic<uint64_t> transferBytesReceived_{0};
    size_t fetchCount_ = 0;
    size_t rangeReaders_ = 1;
    Clock::duration fetchTime_{};
    Clock::duration fetchWaitTime_{};
    bool failed_ = false;
    bool batchingDisabled_ = false;
    const bool copyMode_;
    size_t adaptiveBatchSize_ = 0;
    std::unique_ptr<uint8_t[]> batch_;
    uint64_t batchOffset_ = 0;
    size_t batchLength_ = 0;
    std::array<std::unique_ptr<Prefetch>, 2> prefetch_;
    bool prefetchUnavailable_ = false;
    bool (*cancelWait_)(void*) = nullptr;
    void* cancelContext_ = nullptr;
};

} // namespace dbi::http
