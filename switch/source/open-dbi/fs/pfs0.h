// pfs0.h - minimal PFS0 (NSP partition) reader over a ContentSource.
//
// CLEAN-ROOM from the public PFS0 layout (docs/FORMATS.md + switchbrew): header
// "PFS0", file count, string-table size, then count entries {dataOffset(u64),
// size(u64), nameOffset(u32), pad}, then the string table, then the data region.
#pragma once
#include <cstdint>
#include <cstring>
#include <string>
#include <vector>
#include "../io/content_source.h"

namespace dbi::fs {

inline constexpr uint32_t PFS0_MAX_ENTRIES = 65536;
inline constexpr uint32_t PFS0_MAX_STRING_TABLE = 8 * 1024 * 1024;

struct Pfs0Entry {
    std::string name;
    uint64_t    offset; // absolute offset within the source
    uint64_t    size;
};

class Pfs0 {
public:
    // Parse the PFS0 directory from `src`. Returns false if magic/sizes are invalid.
    bool open(io::ContentSource& src);
    const std::vector<Pfs0Entry>& entries() const { return entries_; }

private:
    std::vector<Pfs0Entry> entries_;
};

inline bool Pfs0::open(io::ContentSource& src) {
    entries_.clear();
    uint8_t hdr[16];
    if (src.size() < sizeof hdr) return false;
    if (src.read(hdr, 0, 16) != 16) return false;
    if (std::memcmp(hdr, "PFS0", 4) != 0) return false;
    auto u32 = [](const uint8_t* p) {
        return uint32_t(p[0]) | (uint32_t(p[1]) << 8) | (uint32_t(p[2]) << 16) | (uint32_t(p[3]) << 24);
    };
    const uint32_t count   = u32(hdr + 4);
    const uint32_t strSize = u32(hdr + 8);
    // Keep directory parsing bounded independently of the package's payload size.
    if (count > PFS0_MAX_ENTRIES || strSize > PFS0_MAX_STRING_TABLE) return false;
    const uint64_t entriesOff = 16;
    const uint64_t strTableOff = entriesOff + uint64_t(count) * 0x18;
    const uint64_t dataOff = strTableOff + strSize;
    if (dataOff > src.size()) return false;

    std::vector<uint8_t> ents(uint64_t(count) * 0x18);
    if (count && src.read(ents.data(), entriesOff, ents.size()) != ents.size()) return false;
    std::vector<uint8_t> strs(strSize);
    if (strSize && src.read(strs.data(), strTableOff, strSize) != strSize) return false;

    auto u64 = [](const uint8_t* p) {
        uint64_t v = 0; for (int i = 7; i >= 0; --i) v = (v << 8) | p[i]; return v;
    };
    std::vector<Pfs0Entry> parsed;
    parsed.reserve(count);
    for (uint32_t i = 0; i < count; ++i) {
        const uint8_t* e = ents.data() + i * 0x18;
        Pfs0Entry pe;
        uint64_t relativeOffset = u64(e + 0);
        pe.size = u64(e + 8);
        uint64_t payloadSize = src.size() - dataOff;
        if (relativeOffset > payloadSize || pe.size > payloadSize - relativeOffset) return false;
        pe.offset = dataOff + relativeOffset;
        uint32_t nameOff = u32(e + 16);
        if (nameOff >= strSize) return false;
        const char* nm = reinterpret_cast<const char*>(strs.data() + nameOff);
        const char* end = reinterpret_cast<const char*>(
            std::memchr(nm, 0, strSize - nameOff));
        if (!end || end == nm) return false;
        pe.name.assign(nm, (size_t)(end - nm));
        parsed.push_back(std::move(pe));
    }
    entries_ = std::move(parsed);
    return true;
}

} // namespace dbi::fs
