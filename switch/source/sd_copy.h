#pragma once

#include "open-dbi/io/content_source.h"

#include <functional>
#include <string>
#include <string_view>
#include <vector>

namespace nxkit {

std::string companionPath(const char* argv0);
bool listSdFolders(std::string_view relativePath, std::vector<std::string>& folders);

// Passing this to receiveFile permits replacing a file at the destination.
struct FileReplacement {
    bool replaced = false;
    std::string warning;
};

std::string receiveFile(dbi::io::ContentSource& source, uint64_t size,
                        const std::string& relativePath, std::string_view updateDigest,
                        const std::function<bool(uint64_t)>& progress,
                        const std::function<void()>& finalizing, FileReplacement* replacement = nullptr);
std::string receiveFolder(dbi::io::ContentSource& source, uint64_t size,
                          const std::string& relativePath, bool& archiveFailed,
                          const std::function<bool(uint64_t)>& progress,
                          const std::function<void()>& finalizing);

}
