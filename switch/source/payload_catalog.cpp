#include "payload_catalog.h"

#include <algorithm>
#include <cctype>
#include <dirent.h>
#include <sys/stat.h>

namespace nxkit {
namespace {

bool regularFile(const std::string& path) {
    struct stat info{};
    return stat(path.c_str(), &info) == 0 && S_ISREG(info.st_mode) && info.st_size > 0;
}

bool binFile(const std::string& name) {
    if (name.size() <= 4 || name[name.size() - 4] != '.') return false;
    return std::tolower(static_cast<unsigned char>(name[name.size() - 3])) == 'b' &&
           std::tolower(static_cast<unsigned char>(name[name.size() - 2])) == 'i' &&
           std::tolower(static_cast<unsigned char>(name[name.size() - 1])) == 'n';
}

} // namespace

std::vector<PayloadFile> listPayloadFiles(const std::string& sdRoot) {
    std::vector<PayloadFile> files;
    const auto reboot = sdRoot + "/atmosphere/reboot_payload.bin";
    const bool hasReboot = regularFile(reboot);
    if (hasReboot) files.push_back({"reboot_payload.bin", reboot});

    const auto directory = sdRoot + "/bootloader/payloads";
    DIR* dir = opendir(directory.c_str());
    if (!dir) return files;
    while (auto* entry = readdir(dir)) {
        const std::string name(entry->d_name);
        if (!binFile(name)) continue;
        const auto path = directory + "/" + name;
        if (regularFile(path)) files.push_back({name, path});
    }
    closedir(dir);
    std::sort(files.begin() + (hasReboot ? 1 : 0), files.end(), [](const auto& a, const auto& b) {
        return a.name < b.name;
    });
    return files;
}

} // namespace nxkit
