// Read a package directory without changing its content bytes or trust policy.
// Layouts: https://switchbrew.org/wiki/Gamecard_Format#PartitionFs
// and https://github.com/nicoboss/nsz/blob/master/docs/formats.md#xcz
#pragma once
#include <algorithm>
#include <limits>
#include <set>
#include <utility>
#include "pfs0.h"

namespace dbi::fs {
namespace package_detail {

constexpr uint64_t KeyAreaSize = 0x1000;
constexpr uint64_t UsualRootOffset = 0xf000;
constexpr uint64_t MaxCardOffset = uint64_t{1} << 48;

inline uint64_t readLe(const uint8_t* p, size_t n) {
    uint64_t result = 0;
    while (n) result = (result << 8) | p[--n];
    return result;
}

inline bool readAt(io::ContentSource& src, uint64_t limit, uint64_t off, void* out, size_t n) {
    return off <= limit && n <= limit - off && src.read(out, off, n) == n;
}

struct HfsDirectory {
    std::vector<Pfs0Entry> entries;
    uint64_t end = 0;
    bool hasHashes = false;
};

inline bool readHfs(io::ContentSource& src, uint64_t off, uint64_t readLimit,
                    uint64_t entryLimit, bool root, HfsDirectory& out) {
    uint8_t hdr[16];
    if (!readAt(src, readLimit, off, hdr, sizeof hdr) || std::memcmp(hdr, "HFS0", 4) != 0) return false;
    const uint64_t count = readLe(hdr + 4, 4), strings = readLe(hdr + 8, 4);
    if (count > (root ? 4 : PFS0_MAX_ENTRIES) || strings > (root ? 0x10000 : PFS0_MAX_STRING_TABLE)) return false;
    const size_t tableSize = count * 0x40;
    const uint64_t tableOff = off + sizeof hdr;
    if (tableSize + strings > readLimit - tableOff) return false;
    const uint64_t dataOff = tableOff + tableSize + strings;
    if (dataOff > entryLimit) return false;
    std::vector<uint8_t> table(tableSize + strings);
    if (!table.empty() && !readAt(src, readLimit, tableOff, table.data(), table.size())) return false;

    HfsDirectory parsed;
    parsed.end = dataOff;
    parsed.entries.reserve(count);
    std::set<std::string> names;
    for (size_t i = 0; i < count; ++i) {
        const uint8_t* e = table.data() + i * 0x40;
        const uint64_t relative = readLe(e, 8), size = readLe(e + 8, 8);
        const uint64_t nameOff = readLe(e + 0x10, 4), hashedBytes = readLe(e + 0x14, 4);
        const uint64_t capacity = entryLimit - dataOff;
        if (relative > capacity || size > capacity - relative || hashedBytes > size) return false;
        // The root of a repacked XCZ may declare alignment beyond EOF, but not
        // for its hashed bytes. Installable entries are always physically bounded.
        const uint64_t start = dataOff + relative;
        if (hashedBytes && (start > readLimit || hashedBytes > readLimit - start)) return false;
        if (nameOff >= strings) return false;
        const char* name = reinterpret_cast<const char*>(table.data() + tableSize + nameOff);
        const size_t searchLen = std::min<uint64_t>(256, strings - nameOff);
        const char* end = static_cast<const char*>(std::memchr(name, '\0', searchLen));
        if (!end || end == name) return false;
        std::string basename(name, end);
        if (basename == "." || basename == ".." || basename.find_first_of("/\\") != std::string::npos) return false;
        if (!names.insert(basename).second) return false;
        parsed.entries.push_back({std::move(basename), start, size});
        parsed.end = std::max(parsed.end, start + size);
        parsed.hasHashes = parsed.hasHashes || hashedBytes != 0;
    }
    // Entries need not be ordered by offset, but nonempty payloads must be disjoint.
    std::vector<std::pair<uint64_t, uint64_t>> ranges;
    ranges.reserve(count);
    for (const auto& e : parsed.entries) if (e.size) ranges.emplace_back(e.offset, e.offset + e.size);
    std::sort(ranges.begin(), ranges.end());
    for (size_t i = 1; i < ranges.size(); ++i) if (ranges[i].first < ranges[i - 1].second) return false;
    out = std::move(parsed);
    return true;
}

inline bool readXciRoot(io::ContentSource& src, uint64_t limit, HfsDirectory& root) {
    uint8_t cardHdr[0x40];
    auto readCardHeader = [&](uint64_t base) {
        return readAt(src, limit, base + 0x100, cardHdr, sizeof cardHdr) && std::memcmp(cardHdr, "HEAD", 4) == 0;
    };
    uint64_t card = 0;
    if (!readCardHeader(card)) {
        card = KeyAreaSize;
        if (!readCardHeader(card)) return false;
    }
    const uint64_t declared = readLe(cardHdr + 0x30, 8);
    // Known XCI layouts keep the root at or before the normal area after the
    // certificate area. A bounded seek also protects a remote size probe.
    if (declared < 0x200 || declared > 0x10000 || declared % 0x200) return false;
    uint64_t rootOff = card + declared;
    uint8_t magic[4];
    if (!readAt(src, limit, rootOff, magic, sizeof magic) || std::memcmp(magic, "HFS0", 4) != 0) {
        // The nsz writer rebuilds HFS0 at the conventional location and may
        // retain the original HEAD address/size/hash after repacking.
        const uint64_t conventional = card + UsualRootOffset;
        if (rootOff == conventional) return false;
        rootOff = conventional;
    }
    return readHfs(src, rootOff, limit, MaxCardOffset, true, root);
}

inline const Pfs0Entry* securePartition(const HfsDirectory& root) {
    const auto it = std::find_if(root.entries.begin(), root.entries.end(), [](const Pfs0Entry& e) {
        return e.name == "secure" && e.size >= 0x10;
    });
    return it == root.entries.end() ? nullptr : &*it;
}

} // namespace package_detail

// For sources whose protocol cannot report a file size. Only reads bounded
// header/directory locations and derives the logical extent, including any
// padding. This does not attest that the declared payload bytes are readable.
inline bool probeXciPackageSize(io::ContentSource& src, uint64_t& size) {
    size = 0;
    package_detail::HfsDirectory root;
    if (!package_detail::readXciRoot(src, package_detail::MaxCardOffset, root) ||
        !package_detail::securePartition(root)) return false;
    size = root.end;
    return true;
}

class Package {
public:
    bool open(io::ContentSource& src) {
        entries_.clear();
        uint8_t magic[4];
        const uint64_t limit = src.size();
        if (!package_detail::readAt(src, limit, 0, magic, sizeof magic)) return false;
        if (std::memcmp(magic, "PFS0", 4) == 0) {
            Pfs0 pfs;
            if (!pfs.open(src)) return false;
            entries_ = pfs.entries();
            return true;
        }

        package_detail::HfsDirectory root, secure;
        if (!package_detail::readXciRoot(src, limit, root)) return false;
        // Repacked HFS0 commonly reserves up to one extra alignment sector in
        // the final root entry, without writing those padding bytes to EOF.
        if (root.end > limit && (root.hasHashes || root.end - limit > 0x200)) return false;
        const Pfs0Entry* partition = package_detail::securePartition(root);
        if (!partition || partition->offset > limit) return false;
        const uint64_t partitionEnd = partition->offset + std::min(partition->size, limit - partition->offset);
        if (!package_detail::readHfs(src, partition->offset, partitionEnd, partitionEnd, false, secure)) return false;
        entries_ = std::move(secure.entries);
        return true;
    }

    // Absolute byte ranges for PFS0 or the XCI/XCZ secure partition only.
    // Container parsing is not authentication. The installer performs its
    // normal content validation on the same original/reconstructed NCA bytes.
    const std::vector<Pfs0Entry>& entries() const { return entries_; }

private:
    std::vector<Pfs0Entry> entries_;
};

} // namespace dbi::fs
