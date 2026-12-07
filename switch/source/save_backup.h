#pragma once

#include "session_client.h"

#include <functional>

namespace nxkit {

using SaveProgress = std::function<bool(uint64_t bytes, uint32_t done, uint32_t total, std::string_view title)>;

struct SaveResult {
    std::string error;
    std::string digest;
    uint64_t bytes = 0;
    uint32_t completed = 0;
};

std::string saveInventory();
SaveResult exportSaves(SessionClient& http, const std::string& job, std::string_view filters, const SaveProgress& progress);
SaveResult restoreSaves(dbi::http::HttpFileSource& source, uint64_t size, std::string_view profile, const SaveProgress& progress);

} // namespace nxkit
