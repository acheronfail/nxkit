#pragma once

#include "open-dbi/io/content_source.h"

#include <functional>
#include <string>
#include <string_view>

namespace nxkit {

std::string companionPath(const char* argv0);
std::string listSdEntries(std::string_view relativePath, bool includeFiles, bool metadata = false);
std::string editSdEntry(std::string_view request);
std::string deleteSdFile(std::string_view relativePath);
std::string sendSdFile(std::string_view relativePath, std::string& digest,
                       const std::function<bool(uint64_t, uint64_t)>& progress,
                       const std::function<bool(uint64_t, std::string_view)>& send);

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
