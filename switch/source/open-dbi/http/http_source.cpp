#include "http_source.h"

#include <algorithm>
#include <cstring>
#include <limits>
#include <new>
#include <switch.h>
namespace dbi::http {
namespace {

constexpr size_t maxRangeSize = 1024 * 1024;
constexpr size_t minAdaptiveBatchSize = 512 * 1024;
constexpr size_t adaptiveBatchStep = 256 * 1024;

char lower(char ch) { return ch >= 'A' && ch <= 'Z' ? static_cast<char>(ch + ('a' - 'A')) : ch; }
bool iequal(std::string_view a, std::string_view b) {
    return a.size() == b.size() && std::equal(a.begin(), a.end(), b.begin(),
        [](char x, char y) { return lower(x) == lower(y); });
}
bool number(std::string_view& value, uint64_t& out) {
    if (value.empty() || value.front() < '0' || value.front() > '9') return false;
    out = 0;
    while (!value.empty() && value.front() >= '0' && value.front() <= '9') {
        unsigned digit = value.front() - '0';
        if (out > (std::numeric_limits<uint64_t>::max() - digit) / 10) return false;
        out = 10 * out + digit;
        value.remove_prefix(1);
    }
    return true;
}

bool take(std::string_view& value, char separator) {
    if (value.empty() || value.front() != separator) return false;
    value.remove_prefix(1);
    return true;
}

bool rangeMatches(const HttpResponse& result, const RequestRange& request,
                  size_t exactLength, ByteRange& range) {
    return result.status == 206 && result.length == exactLength &&
        parseContentRange(result.contentRange, range) &&
        range.first == request.first && range.last == request.last &&
        (request.validator.empty() || result.etag == request.validator);
}

// Only strong, printable entity tags go back into a request header.
bool strongTag(std::string_view value) {
    if (value.size() < 2 || value.size() > 512 || value.front() != '"' || value.back() != '"')
        return false;
    value.remove_prefix(1);
    value.remove_suffix(1);
    return std::all_of(value.begin(), value.end(), [](unsigned char c) {
        return c >= 0x21 && c <= 0x7e && c != '"';
    });
}

} // namespace

struct HttpFileSource::Prefetch {
    explicit Prefetch(HttpFileSource& source) : source(source) {
        mutexInit(&mutex);
        condvarInit(&changed);
    }

    bool start(size_t capacity) {
        buffer.reset(new (std::nothrow) uint8_t[capacity]);
        if (!buffer) return false;
        client = source.client_.prefetchClient(stop);
        if (!client) return false;
        const auto entry = +[](void* state) { static_cast<Prefetch*>(state)->run(); };
        if (R_FAILED(threadCreate(&thread, entry, this, nullptr, 0x20000, 0x2c, -2))) return false;
        if (R_SUCCEEDED(threadStart(&thread))) return true;
        threadClose(&thread);
        return false;
    }

    void request(uint64_t start, size_t count) {
        mutexLock(&mutex);
        offset = start;
        length = count;
        queued = true;
        condvarWakeAll(&changed);
        mutexUnlock(&mutex);
    }

    void run() {
        mutexLock(&mutex);
        while (!stop.load(std::memory_order_relaxed)) {
            if (!queued) {
                condvarWait(&changed, &mutex);
                continue;
            }
            queued = false;
            const auto start = offset;
            const auto count = length;
            mutexUnlock(&mutex);
            const auto transfer = source.requestRange(*client, buffer.get(), start, count);
            mutexLock(&mutex);
            result = transfer;
            ready = true;
            condvarWakeAll(&changed);
        }
        mutexUnlock(&mutex);
    }

    HttpFileSource& source;
    std::atomic<bool> stop{false};
    std::unique_ptr<HttpClient> client;
    std::unique_ptr<uint8_t[]> buffer;
    Thread thread{};
    Mutex mutex{};
    CondVar changed{};
    uint64_t offset = 0;
    size_t length = 0;
    bool queued = false;
    bool ready = false;
    Transfer result;
};

HttpFileSource::HttpFileSource(HttpClient& client, std::string url, bool copyMode)
    : client_(client), url_(std::move(url)), copyMode_(copyMode) {}

HttpFileSource::~HttpFileSource() {
    close();
}

void HttpFileSource::close() {
    if (!prefetch_[0]) return;
    const auto started = Clock::now();
    for (auto& worker : prefetch_) {
        if (!worker) continue;
        mutexLock(&worker->mutex);
        worker->stop.store(true, std::memory_order_relaxed);
        condvarWakeAll(&worker->changed);
        mutexUnlock(&worker->mutex);
    }
    for (auto& worker : prefetch_) {
        if (!worker) continue;
        threadWaitForExit(&worker->thread);
        threadClose(&worker->thread);
        if (worker->ready) record(worker->result, worker->length);
        worker.reset();
    }
    fetchWaitTime_ += Clock::now() - started;
}

void HttpFileSource::cancelWaitWhen(bool (*check)(void*), void* context) {
    cancelWait_ = check;
    cancelContext_ = context;
}

bool parseContentRange(std::string_view header, ByteRange& out) {
    if (!iequal(header.substr(0, 6), "bytes ")) return false;
    header.remove_prefix(6);
    return number(header, out.first) && take(header, '-') && number(header, out.last) &&
           take(header, '/') && number(header, out.total) && header.empty() &&
           out.first <= out.last && out.last < out.total;
}

bool HttpFileSource::probe() {
    close();
    size_ = 0;
    bytesReceived_ = 0;
    transferBytesReceived_ = 0;
    fetchCount_ = 0;
    rangeReaders_ = 1;
    fetchTime_ = {};
    fetchWaitTime_ = {};
    batchLength_ = 0;
    adaptiveBatchSize_ = minAdaptiveBatchSize;
    batchingDisabled_ = false;
    prefetchUnavailable_ = false;
    validator_.clear();
    failed_ = true;
    uint8_t byte;
    HttpResponse result;
    RequestRange request{0, 0, {}};
    ByteRange range{};
    const auto started = Clock::now();
    const bool valid = client_.get(url_, &request, &byte, 1, result) && rangeMatches(result, request, 1, range);
    const auto elapsed = Clock::now() - started;
    fetchWaitTime_ += elapsed;
    record({valid ? FetchResult::Ok : FetchResult::Failed, elapsed}, 1);
    if (!valid) return false;
    if (strongTag(result.etag)) validator_ = std::move(result.etag);
    size_ = range.total;
    failed_ = false;
    return true;
}

HttpFileSource::Transfer HttpFileSource::requestRange(HttpClient& client, void* data,
                                                     uint64_t offset, size_t length) {
    RequestRange request{offset, offset + length - 1, validator_, &transferBytesReceived_};
    HttpResponse response;
    ByteRange range{};
    const auto started = Clock::now();
    const bool ok = client.get(url_, &request, data, length, response);
    Transfer transfer{FetchResult::Failed, Clock::now() - started};
    if (ok && rangeMatches(response, request, length, range) && range.total == size())
        transfer.result = FetchResult::Ok;
    else if (!ok && response.timedOut)
        transfer.result = FetchResult::TimedOut;
    return transfer;
}

HttpFileSource::FetchResult HttpFileSource::record(Transfer transfer, size_t length) {
    ++fetchCount_;
    fetchTime_ += transfer.elapsed;
    if (transfer.result == FetchResult::Ok) bytesReceived_.fetch_add(length, std::memory_order_relaxed);
    return transfer.result;
}

HttpFileSource::FetchResult HttpFileSource::recordBatch(Transfer transfer, size_t length) {
    if (copyMode_ && transfer.result == FetchResult::Ok) {
        // Aim for half a second of data so slow links can feed the SD writer
        // promptly while fast links still amortize each HTTP request.
        const auto seconds = std::max(0.001, std::chrono::duration<double>(transfer.elapsed).count());
        const auto ideal = std::min<double>(client_.sequentialReadSize(), length * 0.5 / seconds);
        adaptiveBatchSize_ = std::max(minAdaptiveBatchSize,
            static_cast<size_t>(ideal) / adaptiveBatchStep * adaptiveBatchStep);
    }
    return record(transfer, length);
}

size_t HttpFileSource::nextBatchSize(uint64_t remaining, size_t limit) const {
    if (copyMode_) limit = std::min(limit, adaptiveBatchSize_);
    return std::min<uint64_t>(remaining, limit);
}

HttpFileSource::FetchResult HttpFileSource::fetchRange(void* data, uint64_t offset, size_t length) {
    const auto transfer = requestRange(client_, data, offset, length);
    fetchWaitTime_ += transfer.elapsed;
    return record(transfer, length);
}

void HttpFileSource::startPrefetch(size_t capacity, size_t count) {
    if (prefetchUnavailable_) return;
    for (size_t i = 0; i < count; ++i) {
        if (prefetch_[i]) continue;
        std::unique_ptr<Prefetch> worker(new (std::nothrow) Prefetch(*this));
        if (!worker || !worker->start(capacity)) {
            prefetchUnavailable_ = true;
            return;
        }
        prefetch_[i] = std::move(worker);
        rangeReaders_ = std::max(rangeReaders_, i + 1);
    }
}

HttpFileSource::Prefetch* HttpFileSource::nextPrefetch() const {
    Prefetch* next = nullptr;
    for (const auto& worker : prefetch_) {
        if (worker && worker->length && (!next || worker->offset < next->offset)) next = worker.get();
    }
    return next;
}

void HttpFileSource::queuePrefetch(uint64_t offset, uint64_t end, size_t batchSize) {
    // While the reader drains the current batch, fill the free slots after any
    // requests already in flight. Completed batches are consumed in file order.
    for (const auto& worker : prefetch_) {
        if (worker && worker->length) offset = std::max(offset, worker->offset + worker->length);
    }
    for (const auto& worker : prefetch_) {
        if (!worker || worker->length || offset >= end) continue;
        const auto length = nextBatchSize(end - offset, batchSize);
        worker->request(offset, length);
        offset += length;
    }
}

HttpFileSource::FetchResult HttpFileSource::loadBatch(Prefetch& worker) {
    mutexLock(&worker.mutex);
    while (!worker.ready) {
        const auto started = Clock::now();
        condvarWaitTimeout(&worker.changed, &worker.mutex, 25'000'000);
        fetchWaitTime_ += Clock::now() - started;
        if (worker.ready) break;
        mutexUnlock(&worker.mutex);
        // Keep controller input and desktop status on the install thread.
        if (cancelWait_ && cancelWait_(cancelContext_)) {
            close();
            return FetchResult::Failed;
        }
        mutexLock(&worker.mutex);
    }
    const auto result = recordBatch(worker.result, worker.length);
    worker.ready = false;
    worker.length = 0;
    if (result == FetchResult::Ok) batch_.swap(worker.buffer);
    mutexUnlock(&worker.mutex);
    return result;
}

size_t HttpFileSource::read(void* destination, uint64_t offset, size_t length) {
    const auto sourceSize = size();
    if (failed_ || offset >= sourceSize || !length) return 0;
    const size_t want = static_cast<size_t>(std::min<uint64_t>(length, sourceSize - offset));
    auto* out = static_cast<uint8_t*>(destination);
    for (size_t done = 0; done < want;) {
        const size_t n = std::min(maxRangeSize, want - done);
        if (fetchRange(out + done, offset + done, n) != FetchResult::Ok) {
            failed_ = true;
            return 0;
        }
        done += n;
    }
    return want;
}

size_t HttpFileSource::readSequential(void* destination, uint64_t offset, size_t length, uint64_t end) {
    end = std::min(end, size());
    if (failed_ || offset >= end || !length) return 0;
    const size_t want = std::min<uint64_t>(length, end - offset);
    const size_t batchSize = client_.sequentialReadSize();
    if (!batchSize || batchingDisabled_ || validator_.empty()) return read(destination, offset, want);

    if (offset < batchOffset_ || offset - batchOffset_ >= batchLength_) {
        auto* pending = nextPrefetch();
        const auto remaining = end - offset;
        if (pending && (pending->offset != offset || pending->length > remaining)) {
            close();
            pending = nullptr;
        }
        const auto count = pending ? pending->length : nextBatchSize(remaining, batchSize);
        if (count <= want && (!copyMode_ || count == remaining) && !pending)
            return read(destination, offset, want);
        if (!batch_) batch_.reset(new (std::nothrow) uint8_t[batchSize]);
        if (!batch_) {
            batchingDisabled_ = true;
            return read(destination, offset, want);
        }
        if (!pending && count < remaining) {
            startPrefetch(batchSize, copyMode_ && remaining >= 2 * batchSize ? prefetch_.size() : 1);
            queuePrefetch(offset, end, batchSize);
            pending = nextPrefetch();
        }
        FetchResult result;
        if (pending) {
            result = loadBatch(*pending);
        } else {
            const auto transfer = requestRange(client_, batch_.get(), offset, count);
            fetchWaitTime_ += transfer.elapsed;
            result = recordBatch(transfer, count);
        }
        if (result == FetchResult::TimedOut && (count > maxRangeSize || prefetch_[1])) {
            close();
            batch_.reset();
            batchLength_ = 0;
            batchingDisabled_ = true;
            return read(destination, offset, want);
        }
        if (result != FetchResult::Ok) {
            failed_ = true;
            return 0;
        }
        batchOffset_ = offset;
        batchLength_ = count;
        queuePrefetch(offset + count, end, batchSize);
    }

    const auto index = static_cast<size_t>(offset - batchOffset_);
    const auto count = std::min(want, batchLength_ - index);
    std::memcpy(destination, batch_.get() + index, count);
    return count;
}

} // namespace dbi::http
