#pragma once
#include <cstdint>
#include <string>

namespace nxkit {
// CNMT packs 6/6/4 public version bits above two internal revision bytes.
// hosversionGet reports one byte per public component.
inline uint32_t systemVersion(uint32_t required) {
    return (required >> 26) << 16 | ((required >> 20) & 63) << 8 | ((required >> 16) & 15);
}

inline std::string versionText(uint32_t version) {
    return std::to_string(version >> 16 & 255) + "." + std::to_string(version >> 8 & 255) +
           "." + std::to_string(version & 255);
}
}
