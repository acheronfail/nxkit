#pragma once

#include <cstdint>
#include <vector>

namespace nxkit {

// Fusee Gelee transfer image, before the USB control request that starts it.
std::vector<uint8_t> makeRcmImage(const std::vector<uint8_t>& payload);

} // namespace nxkit
