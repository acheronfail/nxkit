#pragma once

#include <string>

namespace nxkit {

struct InjectResult {
    bool sent = false;
    std::string message;
};

InjectResult injectRcmPayload(const std::string& path);
void pollRcmTrigger();

} // namespace nxkit
