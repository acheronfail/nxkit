#include "http_source.h"

#include <algorithm>
#include <limits>
namespace dbi::http {
namespace {

constexpr size_t maxRangeSize = 1024 * 1024;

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

bool parseContentRange(std::string_view header, ByteRange& out) {
    if (!iequal(header.substr(0, 6), "bytes ")) return false;
    header.remove_prefix(6);
    return number(header, out.first) && take(header, '-') && number(header, out.last) &&
           take(header, '/') && number(header, out.total) && header.empty() &&
           out.first <= out.last && out.last < out.total;
}

bool HttpFileSource::probe() {
    size_ = 0;
    bytesReceived_ = 0;
    validator_.clear();
    failed_ = true;
    uint8_t byte;
    HttpResponse result;
    RequestRange request{0, 0, {}};
    ByteRange range{};
    if (!client_.get(url_, &request, &byte, 1, result) || !rangeMatches(result, request, 1, range))
        return false;
    if (strongTag(result.etag)) validator_ = std::move(result.etag);
    size_ = range.total;
    bytesReceived_ = 1;
    failed_ = false;
    return true;
}

size_t HttpFileSource::read(void* destination, uint64_t offset, size_t length) {
    if (failed_ || offset >= size_ || !length) return 0;
    const size_t want = static_cast<size_t>(std::min<uint64_t>(length, size_ - offset));
    auto* out = static_cast<uint8_t*>(destination);
    for (size_t done = 0; done < want;) {
        const size_t n = std::min(maxRangeSize, want - done);
        RequestRange request{offset + done, offset + done + n - 1, validator_};
        HttpResponse result;
        ByteRange range{};
        if (!client_.get(url_, &request, out + done, n, result) ||
            !rangeMatches(result, request, n, range) || range.total != size_) {
            failed_ = true;
            return 0;
        }
        bytesReceived_ += n;
        done += n;
    }
    return want;
}

} // namespace dbi::http
