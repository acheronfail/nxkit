#include "storage_info.h"
#include "open-dbi/crypto/ncz.h"
#include "open-dbi/fs/package.h"
#include "open-dbi/install/installer.h"

#include <switch.h>
#include <cstring>
#include <map>
#include <string_view>

namespace nxkit {
namespace {

struct ContentSize {
    uint64_t bytes;
    bool metadata;
};

using PackageContents = std::map<dbi::install::ContentId, ContentSize>;

bool readPackageContents(dbi::io::ContentSource& source, PackageContents& contents) {
    dbi::fs::Package package;
    if (!package.open(source)) return false;
    bool hasMeta = false;
    for (const auto& entry : package.entries()) {
        const std::string_view name = entry.name;
        const auto endsWith = [&](std::string_view suffix) {
            return name.size() >= suffix.size() && name.substr(name.size() - suffix.size()) == suffix;
        };
        const bool compressed = endsWith(".ncz");
        if (!compressed && !endsWith(".nca")) continue;
        const bool metadata = endsWith(".cnmt.nca") || endsWith(".cnmt.ncz");
        dbi::install::ContentId id;
        if (!dbi::install::parseContentId(entry.name, id)) return false;
        const auto size = compressed ? dbi::crypto::nczReconstructedSize(source, entry.offset, entry.size) : entry.size;
        if (!size) return false;
        auto [it, inserted] = contents.emplace(id, ContentSize{size, metadata});
        if (!inserted && it->second.bytes != size) return false;
        it->second.metadata |= metadata;
        hasMeta |= metadata;
    }
    return hasMeta;
}

std::string readStorage(NcmStorageId id, const char* target, const PackageContents* contents) {
    NcmContentStorage storage{};
    if (R_FAILED(ncmOpenContentStorage(&storage, id))) return {};
    std::string result;
    s64 available = 0, capacity = 0;
    if (R_SUCCEEDED(ncmContentStorageGetFreeSpaceSize(&storage, &available)) && available >= 0 &&
        R_SUCCEEDED(ncmContentStorageGetTotalSpaceSize(&storage, &capacity)) && capacity > 0) {
        result = std::string(target) + "=" + std::to_string(available) + "&" + target + "_capacity=" + std::to_string(capacity) + "&";
    }
    if (contents) {
        uint64_t minimum = 0, maximum = 0;
        bool resolved = true;
        for (const auto& [id, size] : *contents) {
            bool exists = false;
            NcmContentId cid{};
            std::memcpy(cid.c, id.data(), id.size());
            if (R_FAILED(ncmContentStorageHas(&storage, &exists, &cid))) { resolved = false; break; }
            if (exists) continue;
            if (size.bytes > UINT64_MAX - maximum) { resolved = false; break; }
            maximum += size.bytes;
            if (size.metadata) minimum += size.bytes;
        }
        if (resolved) result += std::string(target) + "_min=" + std::to_string(minimum) + "&" + target + "_max=" + std::to_string(maximum) + "&";
    }
    ncmContentStorageClose(&storage);
    return result;
}

std::string readStorageInfo(const PackageContents* contents) {
    if (R_FAILED(ncmInitialize())) return {};
    auto result = readStorage(NcmStorageId_SdCard, "sd", contents) + readStorage(NcmStorageId_BuiltInUser, "nand", contents);
    ncmExit();
    return result;
}

}

std::string storageInfo() { return readStorageInfo(nullptr); }

std::string inspectPackage(dbi::io::ContentSource& source) {
    PackageContents contents;
    if (!readPackageContents(source, contents)) return "error=Could+not+read+package+content+sizes";
    return readStorageInfo(&contents);
}

}
