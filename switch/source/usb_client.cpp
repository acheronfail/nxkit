#include "usb_client.h"

#include <algorithm>
#include <array>
#include <charconv>
#include <cstring>

namespace nxkit {
namespace {

using dbi::http::HttpResponse;
using dbi::http::RequestRange;

constexpr char magic[] = "NXK1";
constexpr size_t headerSize = 12;
constexpr size_t metadataLimit = 2048;
constexpr size_t rangeLimit = 1024 * 1024;
constexpr size_t catalogLimit = 8 * 1024 * 1024;

void storeSize(uint8_t* bytes, size_t size) {
    for (int i = 0; i < 4; ++i) bytes[i] = (size >> (8 * i)) & 255;
}

uint32_t readSize(const uint8_t* bytes) {
    uint32_t value = 0;
    for (int i = 0; i < 4; ++i) value |= uint32_t(bytes[i]) << (8 * i);
    return value;
}

std::string_view headerValue(const char* header, std::string_view prefix) {
    if (!header) return {};
    std::string_view value(header);
    if (value.substr(0, prefix.size()) != prefix) return {};
    return value.substr(prefix.size());
}

bool readMetadata(std::string_view metadata, HttpResponse& response) {
    auto first = metadata.find('\n');
    if (first == std::string_view::npos) return false;
    auto second = metadata.find('\n', first + 1);
    if (second == std::string_view::npos) return false;
    const auto [end, error] = std::from_chars(metadata.data(), metadata.data() + first, response.status);
    if (error != std::errc{} || end != metadata.data() + first ||
        response.status < 100 || response.status > 599) return false;
    response.contentRange = metadata.substr(first + 1, second - first - 1);
    response.etag = metadata.substr(second + 1);
    return true;
}

}

bool UsbClient::get(const std::string& path, const RequestRange* range, void* data,
                    size_t capacity, HttpResponse& response) {
    response = {};
    std::string metadata = "GET " + path + '\n';
    if (range) {
        if (rangeCanceled() || range->last < range->first) return false;
        metadata += "bytes=" + std::to_string(range->first) + '-' + std::to_string(range->last);
    }
    metadata += '\n';
    if (range) metadata += range->validator;
    cable_.setWaitMode(range ? UsbBulk::Wait::Transfer : UsbBulk::Wait::Idle);
    const bool ok = exchange(metadata, {}, data, capacity, response);
    if (ok && range && range->received) range->received->fetch_add(response.length, std::memory_order_relaxed);
    return ok && (!range || !rangeCanceled());
}

bool UsbClient::post(const std::string& path, std::string_view body, const char* contentType,
                     const char* customHeader, std::string& reply, long& status) {
    std::string metadata = "POST " + path + '\n';
    metadata += headerValue(contentType, "Content-Type: ");
    metadata += '\n';
    metadata += headerValue(customHeader, "X-NXKit-Warning: ");

    char payload[512];
    HttpResponse response{};
    // Storage and catalog reports can also be the first request after a disconnect.
    const bool job = path.find("/jobs/") != std::string::npos;
    cable_.setWaitMode(disconnecting_ ? UsbBulk::Wait::Disconnect :
                       job ? UsbBulk::Wait::Transfer : UsbBulk::Wait::Idle);
    const bool ok = exchange(metadata, body, payload, sizeof payload, response);
    reply.assign(payload, response.length);
    status = response.status;
    return ok;
}

bool UsbClient::exchange(std::string_view metadata, std::string_view body, void* output,
                          size_t capacity, HttpResponse& response) {
    if (!available() || metadata.empty() || metadata.size() > metadataLimit || body.size() > catalogLimit)
        return false;
    std::array<uint8_t, headerSize> header{};
    std::memcpy(header.data(), magic, 4);
    storeSize(header.data() + 4, metadata.size());
    storeSize(header.data() + 8, body.size());
    if (!cable_.write(header.data(), header.size()) || !cable_.write(metadata.data(), metadata.size()))
        return false;
    while (!body.empty()) {
        const size_t size = std::min(body.size(), usbChunkSize);
        if (!cable_.write(body.data(), size)) return false;
        body.remove_prefix(size);
    }

    if (!cable_.read(header.data(), header.size())) return false;
    const auto metadataSize = readSize(header.data() + 4);
    const auto bodySize = readSize(header.data() + 8);
    if (std::memcmp(header.data(), magic, 4) != 0 || metadataSize == 0 ||
        metadataSize > metadataLimit || bodySize > rangeLimit) {
        failed_ = true;
        return false;
    }
    std::array<char, metadataLimit> reply{};
    if (!cable_.read(reply.data(), metadataSize)) return false;
    if (!readMetadata({reply.data(), metadataSize}, response)) {
        failed_ = true;
        return false;
    }

    auto* bytes = static_cast<uint8_t*>(output);
    const bool fits = bodySize <= capacity;
    for (size_t pos = 0; pos < bodySize;) {
        const size_t size = std::min<size_t>(bodySize - pos, usbChunkSize);
        if (!cable_.read(fits ? bytes + pos : nullptr, size)) return false;
        pos += size;
    }
    if (fits) response.length = bodySize;
    gone_ = response.status == 410;
    return fits && !gone_;
}

}
