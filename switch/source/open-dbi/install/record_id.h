#pragma once
#include <cstdint>

namespace dbi::install {

// Patch and add-on content meta IDs refer to a base application record in ns.
inline uint64_t applicationIdForMeta(uint64_t metaId, uint8_t metaType) {
    if (metaType == 0x81) return metaId & ~0x800ULL;
    if (metaType == 0x82) return (metaId ^ 0x1000ULL) & ~0xFFFULL;
    return metaId;
}

} // namespace dbi::install
