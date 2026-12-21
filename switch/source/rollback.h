#pragma once
#include <cstdint>
#include <functional>
#include <string>
#include <string_view>

namespace nxkit {
struct RollbackResult {
    const char* state;
    std::string message;
};
using ConfirmRemoval = std::function<bool(const std::string& code)>;
RollbackResult rollbackUpdate(uint64_t appId, std::string_view expected, const ConfirmRemoval& confirm);
RollbackResult resetRequiredVersion(uint64_t appId, std::string_view expected);
}
