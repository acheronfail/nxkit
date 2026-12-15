#include "http_client.h"

#include <algorithm>
#include <cstring>
#include <limits>
#include <new>
#include <curl/curl.h>

namespace dbi::http {
namespace {

struct Transfer {
    uint8_t* out;
    size_t capacity;
    HttpResponse& result;
    std::atomic<uint64_t>* received;
    size_t headerBytes = 0;
    bool seenRange = false;
    bool seenTag = false;
    bool encoded = false;
};

bool starts(std::string_view value, std::string_view token) {
    if (value.size() < token.size()) return false;
    for (size_t i = 0; i < token.size(); ++i) {
        char c = value[i];
        if (c >= 'A' && c <= 'Z') c = static_cast<char>(c + 'a' - 'A');
        if (c != token[i]) return false;
    }
    return true;
}

std::string_view trim(std::string_view value) {
    const auto first = value.find_first_not_of(" \t\r\n");
    if (first == std::string_view::npos) return {};
    return value.substr(first, value.find_last_not_of(" \t\r\n") - first + 1);
}

size_t collectHeader(char* data, size_t itemSize, size_t count, void* opaque) {
    auto& transfer = *static_cast<Transfer*>(opaque);
    if (itemSize && count > std::numeric_limits<size_t>::max() / itemSize) return 0;
    size_t length = itemSize * count;
    if (length > 64 * 1024 - transfer.headerBytes) return 0;
    transfer.headerBytes += length;
    std::string_view line(data, length);
    if (starts(line, "http/")) {
        transfer.result.contentRange.clear();
        transfer.result.etag.clear();
        transfer.seenRange = transfer.seenTag = transfer.encoded = false;
    } else if (starts(line, "content-range:")) {
        if (transfer.seenRange || length > 192) return 0;
        transfer.seenRange = true;
        transfer.result.contentRange = trim(line.substr(14));
    } else if (starts(line, "etag:")) {
        if (transfer.seenTag || length > 1024) return 0;
        transfer.seenTag = true;
        transfer.result.etag = trim(line.substr(5));
    } else if (starts(line, "content-encoding:")) {
        const auto value = trim(line.substr(17));
        if (value.size() != 8 || !starts(value, "identity")) transfer.encoded = true;
    }
    return length;
}

size_t collectBody(char* data, size_t itemSize, size_t count, void* opaque) {
    auto& transfer = *static_cast<Transfer*>(opaque);
    if (itemSize && count > std::numeric_limits<size_t>::max() / itemSize) return 0;
    size_t length = itemSize * count;
    if (length > transfer.capacity - transfer.result.length || transfer.encoded) return 0;
    if (length) std::memcpy(transfer.out + transfer.result.length, data, length);
    transfer.result.length += length;
    if (transfer.received && length) transfer.received->fetch_add(length, std::memory_order_relaxed);
    return length;
}

} // namespace

CurlHttpClient::CurlHttpClient(long timeoutSeconds) : CurlHttpClient(timeoutSeconds, true) {}

CurlHttpClient::CurlHttpClient(long timeoutSeconds, bool initializeGlobal)
    : timeout_(std::clamp(timeoutSeconds, 1L, 60L)) {
    if (initializeGlobal) {
        initialized_ = curl_global_init(CURL_GLOBAL_DEFAULT) == CURLE_OK;
        if (!initialized_) return;
    }
    easy_ = curl_easy_init();
}

CurlHttpClient::~CurlHttpClient() {
    if (easy_) curl_easy_cleanup(easy_);
    if (initialized_) curl_global_cleanup();
}

std::unique_ptr<nxkit::SessionClient> CurlHttpClient::backgroundClient(std::atomic<bool>& stop) {
    if (!available()) return {};
    // The session owns curl_global_init; the worker owns a separate easy handle.
    std::unique_ptr<CurlHttpClient> client(new (std::nothrow) CurlHttpClient(timeout_, false));
    if (!client || !client->available()) return {};
    client->stop_ = &stop;
    return client;
}

std::unique_ptr<HttpClient> CurlHttpClient::prefetchClient(std::atomic<bool>& stop) {
    return backgroundClient(stop);
}

bool CurlHttpClient::get(const std::string& url, const RequestRange* range, void* data,
                         size_t capacity, HttpResponse& response) {
    return request(url, range, {}, nullptr, nullptr, data, capacity, response);
}

bool CurlHttpClient::post(const std::string& url, std::string_view body, const char* contentType,
                          const char* customHeader, std::string& reply, long& status) {
    char buffer[512];
    HttpResponse response;
    const bool ok = request(url, nullptr, body, contentType, customHeader, buffer, sizeof buffer, response);
    reply.assign(buffer, response.length);
    status = response.status;
    return ok;
}

bool CurlHttpClient::request(const std::string& url, const RequestRange* range, std::string_view body,
                             const char* contentType, const char* customHeader, void* data,
                             size_t capacity, HttpResponse& response) {
    response = {};
    if (!available() || (!data && capacity) || (stop_ && stop_->load(std::memory_order_relaxed))) return false;
    CURL* easy = easy_;
    curl_easy_reset(easy);

    // Use the selected LAN origin and ignore ambient proxy and credential settings.
#if LIBCURL_VERSION_NUM >= 0x075500
    if (curl_easy_setopt(easy, CURLOPT_PROTOCOLS_STR, "HTTP") != CURLE_OK) return false;
#else
    if (curl_easy_setopt(easy, CURLOPT_PROTOCOLS, CURLPROTO_HTTP) != CURLE_OK)
        return false;
#endif
    if (curl_easy_setopt(easy, CURLOPT_URL, url.c_str()) ||
        curl_easy_setopt(easy, CURLOPT_FOLLOWLOCATION, 0L) ||
        curl_easy_setopt(easy, CURLOPT_NETRC, CURL_NETRC_IGNORED) ||
        curl_easy_setopt(easy, CURLOPT_PROXY, "") ||
        curl_easy_setopt(easy, CURLOPT_NOSIGNAL, 1L) ||
        curl_easy_setopt(easy, CURLOPT_CONNECTTIMEOUT, timeout_) ||
        curl_easy_setopt(easy, CURLOPT_LOW_SPEED_LIMIT, 1L) ||
        curl_easy_setopt(easy, CURLOPT_LOW_SPEED_TIME, timeout_) ||
        curl_easy_setopt(easy, CURLOPT_TIMEOUT_MS, disconnecting_ ? 250L : (range ? 20000L : 10000L)) ||
        curl_easy_setopt(easy, CURLOPT_HTTP_CONTENT_DECODING, 0L) ||
        curl_easy_setopt(easy, CURLOPT_ACCEPT_ENCODING, "identity") ||
        curl_easy_setopt(easy, CURLOPT_USERAGENT, "NXKit Companion"))
        return false;
    if (range || stop_) {
        const auto check = +[](void* self, curl_off_t, curl_off_t, curl_off_t, curl_off_t) {
            auto& client = *static_cast<CurlHttpClient*>(self);
            const bool stopped = client.stop_ && client.stop_->load(std::memory_order_relaxed);
            return (stopped || client.rangeCanceled()) ? 1 : 0;
        };
        if (curl_easy_setopt(easy, CURLOPT_NOPROGRESS, 0L) ||
            curl_easy_setopt(easy, CURLOPT_XFERINFODATA, this) ||
            curl_easy_setopt(easy, CURLOPT_XFERINFOFUNCTION, check))
            return false;
    }
    std::string rangeValue, ifMatch;
    curl_slist* headers = nullptr;
    if (contentType) {
        if (curl_easy_setopt(easy, CURLOPT_POST, 1L) ||
            curl_easy_setopt(easy, CURLOPT_POSTFIELDSIZE_LARGE, static_cast<curl_off_t>(body.size())) ||
            curl_easy_setopt(easy, CURLOPT_POSTFIELDS, body.empty() ? "" : body.data()))
            return false;
        headers = curl_slist_append(nullptr, contentType);
        if (!headers) return false;
        if (customHeader) {
            auto* extended = curl_slist_append(headers, customHeader);
            if (!extended) {
                curl_slist_free_all(headers);
                return false;
            }
            headers = extended;
        }
    }
    if (range) {
        if (range->last < range->first) return false;
        if (capacity >= 128 * 1024 && curl_easy_setopt(easy, CURLOPT_BUFFERSIZE, 128L * 1024) != CURLE_OK) return false;
        rangeValue = std::to_string(range->first) + '-' + std::to_string(range->last);
        if (curl_easy_setopt(easy, CURLOPT_RANGE, rangeValue.c_str()) != CURLE_OK) return false;
        if (!range->validator.empty()) {
            if (range->validator.find_first_of("\r\n") != std::string::npos) return false;
            ifMatch = "If-Match: " + range->validator;
            headers = curl_slist_append(nullptr, ifMatch.c_str());
            if (!headers) return false;
        }
    }

    Transfer transfer{static_cast<uint8_t*>(data), capacity, response, range ? range->received : nullptr};
    const bool configured = curl_easy_setopt(easy, CURLOPT_HTTPHEADER, headers) == CURLE_OK &&
        curl_easy_setopt(easy, CURLOPT_HEADERFUNCTION, collectHeader) == CURLE_OK &&
        curl_easy_setopt(easy, CURLOPT_HEADERDATA, &transfer) == CURLE_OK &&
        curl_easy_setopt(easy, CURLOPT_WRITEFUNCTION, collectBody) == CURLE_OK &&
        curl_easy_setopt(easy, CURLOPT_WRITEDATA, &transfer) == CURLE_OK;
    const auto transferResult = configured ? curl_easy_perform(easy) : CURLE_FAILED_INIT;
    response.timedOut = transferResult == CURLE_OPERATION_TIMEDOUT;
    const bool ok = transferResult == CURLE_OK &&
        curl_easy_getinfo(easy, CURLINFO_RESPONSE_CODE, &response.status) == CURLE_OK;
    curl_easy_setopt(easy, CURLOPT_HTTPHEADER, static_cast<curl_slist*>(nullptr));
    curl_slist_free_all(headers);
    gone_ = response.status == 410;
    return ok && !transfer.encoded && !gone_;
}

} // namespace dbi::http
