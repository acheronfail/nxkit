#pragma once

#include "open-dbi/io/content_source.h"

#include <functional>
#include <string>
#include <string_view>
#include <vector>

namespace nxkit {

std::string companionPath(const char* argv0);
bool listSdFolders(std::string_view relativePath, std::vector<std::string>& folders);
std::string receiveFile(dbi::io::ContentSource& source, uint64_t size,
                        const std::string& relativePath, std::string_view updateDigest,
                        const std::function<bool(uint64_t)>& progress,
                        const std::function<void()>& finalizing);

}
