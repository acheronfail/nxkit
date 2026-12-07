#include "sd_copy.h"

#include <switch.h>
#include <algorithm>
#include <cerrno>
#include <cstdio>
#include <cstring>
#include <dirent.h>
#include <fcntl.h>
#include <sys/stat.h>
#include <unistd.h>
#include <vector>

namespace nxkit {
namespace {

bool validPath(std::string_view path) {
    if (path.empty() || path.size() > 384) return false;
    while (true) {
        const auto slash = path.find('/');
        const auto name = path.substr(0, slash);
        if (name.empty() || name.size() > 255 || name.back() == '.' || name.back() == ' ' ||
            name.find_first_of("\\:*?\"<>|") != std::string_view::npos ||
            std::any_of(name.begin(), name.end(), [](unsigned char c) { return c < ' ' || c == 0x7f; }))
            return false;
        if (slash == std::string_view::npos) return true;
        path.remove_prefix(slash + 1);
    }
}

bool makeDirectories(const std::string& filePath) {
    for (size_t position = 6; (position = filePath.find('/', position)) != std::string::npos; ++position) {
        const auto dir = filePath.substr(0, position);
        if (mkdir(dir.c_str(), 0777) == 0) continue;
        struct stat info{};
        if (errno != EEXIST || stat(dir.c_str(), &info) != 0 || !S_ISDIR(info.st_mode)) return false;
    }
    return true;
}

uint64_t readLE(const u8* data, size_t length) {
    uint64_t result = 0;
    for (size_t i = 0; i < length; ++i) result |= uint64_t(data[i]) << (8 * i);
    return result;
}

bool isCompanion(const std::string& path, uint64_t size) {
    auto* file = std::fopen(path.c_str(), "rb");
    if (!file) return false;
    const bool valid = [&] {
        u8 header[32];
        if (std::fread(header, 1, sizeof header, file) != sizeof header ||
            std::memcmp(header + 16, "NRO0", 4) != 0) return false;
        const uint64_t assetsStart = readLE(header + 24, 4);
        u8 assets[56];
        if (assetsStart < sizeof header || assetsStart > size || size - assetsStart < sizeof assets ||
            std::fseek(file, assetsStart, SEEK_SET) != 0 ||
            std::fread(assets, 1, sizeof assets, file) != sizeof assets ||
            std::memcmp(assets, "ASET", 4) != 0) return false;
        const uint64_t nacpStart = readLE(assets + 24, 8), nacpSize = readLE(assets + 32, 8);
        constexpr char title[] = "NXKit Companion";
        char found[sizeof title];
        return nacpStart >= sizeof assets && nacpStart <= size - assetsStart &&
            nacpSize >= sizeof title && nacpSize <= size - assetsStart - nacpStart &&
            std::fseek(file, assetsStart + nacpStart, SEEK_SET) == 0 &&
            std::fread(found, 1, sizeof found, file) == sizeof found && std::memcmp(found, title, sizeof title) == 0;
    }();
    std::fclose(file);
    return valid;
}

bool writeAll(int file, const u8* data, size_t length) {
    while (length) {
        const auto written = write(file, data, length);
        if (written < 0 && errno == EINTR) continue;
        if (written <= 0) return false;
        data += written;
        length -= written;
    }
    return true;
}

bool digestMatches(Sha256Context& hash, std::string_view expected) {
    u8 value[32];
    sha256ContextGetHash(&hash, value);
    constexpr char hex[] = "0123456789abcdef";
    if (expected.size() != sizeof value * 2) return false;
    for (size_t i = 0; i < sizeof value; ++i) {
        if (expected[2 * i] != hex[value[i] >> 4] || expected[2 * i + 1] != hex[value[i] & 15]) return false;
    }
    return true;
}

}

std::string companionPath(const char* argv0) {
    std::string_view path = argv0 ? argv0 : "";
    if (path.substr(0, 6) == "sdmc:/") path.remove_prefix(6);
    else if (!path.empty() && path.front() == '/') path.remove_prefix(1);
    if (path.size() >= 4 && path.substr(path.size() - 4) == ".nro" && validPath(path))
        return std::string(path);
    return "switch/nxkit-companion.nro";
}

bool listSdFolders(std::string_view relativePath, std::vector<std::string>& folders) {
    if (!relativePath.empty() && !validPath(relativePath)) return false;
    const std::string path = "sdmc:/" + std::string(relativePath);
    DIR* dir = opendir(path.c_str());
    if (!dir) return false;
    bool ok = true;
    size_t bytes = 0;
    while (true) {
        errno = 0;
        const dirent* entry = readdir(dir);
        if (!entry) {
            ok = errno == 0;
            break;
        }
        const std::string_view name(entry->d_name);
        if (!validPath(name) || name.find('/') != std::string_view::npos ||
            (!relativePath.empty() && relativePath.size() + 1 + name.size() > 384)) continue;
        if (entry->d_type != DT_DIR) {
            if (entry->d_type != DT_UNKNOWN) continue;
            struct stat information{};
            const auto entryPath = path + (relativePath.empty() ? "" : "/") + std::string(name);
            if (stat(entryPath.c_str(), &information) || !S_ISDIR(information.st_mode)) continue;
        }
        bytes += name.size() + 1;
        if (bytes > 256 * 1024) { ok = false; break; }
        folders.emplace_back(name);
    }
    closedir(dir);
    return ok;
}

std::string receiveFile(dbi::io::ContentSource& source, uint64_t size,
                        const std::string& relativePath, std::string_view updateDigest,
                        const std::function<bool(uint64_t)>& progress,
                        const std::function<void()>& finalizing) {
    if (!validPath(relativePath)) return "Invalid SD card path";
    if (source.size() != size) return "File size changed during transfer";
    const bool update = !updateDigest.empty();
    const std::string destination = "sdmc:/" + relativePath;
    struct stat existing{};
    const bool exists = stat(destination.c_str(), &existing) == 0;
    if (update) {
        if (!exists || !S_ISREG(existing.st_mode) || !isCompanion(destination, existing.st_size))
            return "Could not locate the running NXKit Companion NRO";
    } else if (exists) {
        return "A file with this name already exists on the SD card";
    }
    if (!makeDirectories(destination)) return "Could not create the SD destination folder";

    const auto dir = destination.substr(0, destination.find_last_of('/') + 1);
    const auto staged = dir + ".nxkit-" + std::to_string(armGetSystemTick()) + ".part";
    const int file = open(staged.c_str(), O_WRONLY | O_CREAT | O_EXCL, 0666);
    if (file < 0) return "Could not create the temporary file on the SD card";

    Sha256Context hash{};
    if (update) sha256ContextCreate(&hash);
    std::string error;
    std::vector<u8> bytes(256 * 1024);
    uint64_t offset = 0;
    while (progress(offset) && offset < size) {
        const auto count = static_cast<size_t>(std::min<uint64_t>(bytes.size(), size - offset));
        if (source.read(bytes.data(), offset, count) != count) {
            error = "Could not read file data from NXKit";
            break;
        }
        if (!writeAll(file, bytes.data(), count)) {
            error = "Could not write to the SD card";
            break;
        }
        if (update) sha256ContextUpdate(&hash, bytes.data(), count);
        offset += count;
    }
    if (error.empty() && (offset != size || !progress(offset))) error = "File transfer canceled";
    if (error.empty() && fsync(file) != 0) error = "Could not flush the file to the SD card";
    if (close(file) != 0 && error.empty()) error = "Could not close the file on the SD card";
    if (error.empty() && update && (!digestMatches(hash, updateDigest) || !isCompanion(staged, size)))
        error = "The received file is not a valid NXKit Companion update";

    if (error.empty()) {
        finalizing();
        if (update) {
            const auto backup = destination + ".previous";
            if (stat(backup.c_str(), &existing) == 0) {
                error = "An earlier companion backup already exists beside the NRO";
            } else if (std::rename(destination.c_str(), backup.c_str()) != 0) {
                error = "Could not move the current companion aside";
            } else if (std::rename(staged.c_str(), destination.c_str()) != 0) {
                error = "Could not activate the new companion";
                if (std::rename(backup.c_str(), destination.c_str()) != 0)
                    error += ". The previous NRO is saved with a .previous suffix.";
            } else {
                std::remove(backup.c_str());
            }
        } else if (stat(destination.c_str(), &existing) == 0 ||
                   std::rename(staged.c_str(), destination.c_str()) != 0) {
            error = "The destination already exists or could not be saved";
        }
    }
    if (!error.empty()) std::remove(staged.c_str());
    return error;
}

}
