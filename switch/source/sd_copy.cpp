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

constexpr size_t copyChunkSize = 1024 * 1024;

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

void finishFile(int file, std::string& error) {
    if (error.empty() && fsync(file) != 0) error = "Could not flush the file to the SD card";
    if (close(file) != 0 && error.empty()) error = "Could not close the file on the SD card";
}

std::string publishFile(const std::string& staged, const std::string& destination, FileReplacement* replacement) {
    struct stat existing{};
    if (lstat(destination.c_str(), &existing) != 0) {
        if (errno == ENOENT && std::rename(staged.c_str(), destination.c_str()) == 0) return {};
        return "Could not save the file to the SD card";
    }
    if (!replacement) return "A file or folder with this name already exists on the SD card";
    if (!S_ISREG(existing.st_mode)) return "The SD destination is a folder or another non-file item";

    // Horizon requires the destination to be absent before renaming a file.
    const auto backup = staged + ".previous";
    if (lstat(backup.c_str(), &existing) == 0 || errno != ENOENT ||
        std::rename(destination.c_str(), backup.c_str()) != 0) return "Could not save the original file before replacing it";

    const auto recovery = "The original is saved beside the destination as " + backup.substr(backup.find_last_of('/') + 1) + '.';
    if (std::rename(staged.c_str(), destination.c_str()) != 0) {
        if (std::rename(backup.c_str(), destination.c_str()) == 0) return "Could not replace the file. The original was restored.";
        return "Could not replace the file. " + recovery;
    }
    replacement->replaced = true;
    if (std::remove(backup.c_str()) != 0) replacement->warning = "File replaced. " + recovery;
    return {};
}

class FolderStream {
public:
    explicit FolderStream(dbi::io::ContentSource& source) : source_(source), buffer_(copyChunkSize) {}

    bool read(void* destination, size_t length) {
        auto* out = static_cast<u8*>(destination);
        while (length) {
            if (!available()) return false;
            const size_t count = std::min(length, end_ - start_);
            std::memcpy(out, buffer_.data() + start_, count);
            consume(count);
            out += count;
            length -= count;
        }
        return true;
    }

    std::string writeFile(const std::string& path, uint64_t size,
                          const std::function<bool(uint64_t)>& progress) {
        const int file = open(path.c_str(), O_WRONLY | O_CREAT | O_EXCL, 0666);
        if (file < 0) return "Could not create a file on the SD card";
        std::string error;
        while (size) {
            if (!progress(position_)) {
                error = "Folder transfer canceled";
                break;
            }
            if (!available()) {
                error = "Could not read folder data from NXKit";
                break;
            }
            const size_t count = std::min<uint64_t>(size, end_ - start_);
            if (!writeAll(file, buffer_.data() + start_, count)) {
                error = "Could not write to the SD card";
                break;
            }
            consume(count);
            size -= count;
        }
        finishFile(file, error);
        return error;
    }

    uint64_t position() const { return position_; }

private:
    bool available() {
        if (start_ != end_) return true;
        start_ = 0;
        const auto count = std::min<uint64_t>(buffer_.size(), source_.size() - position_);
        end_ = count ? source_.readSequential(buffer_.data(), position_, count, source_.size()) : 0;
        return end_ != 0;
    }

    void consume(size_t count) {
        start_ += count;
        position_ += count;
    }

    dbi::io::ContentSource& source_;
    std::vector<u8> buffer_;
    uint64_t position_ = 0;
    size_t start_ = 0, end_ = 0;
};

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
                        const std::function<void()>& finalizing, FileReplacement* replacement) {
    if (replacement) *replacement = {};
    if (!validPath(relativePath)) return "Invalid SD card path";
    if (source.size() != size) return "File size changed during transfer";
    const bool update = !updateDigest.empty();
    const std::string destination = "sdmc:/" + relativePath;
    struct stat existing{};
    const bool exists = lstat(destination.c_str(), &existing) == 0;
    if (update) {
        if (!exists || !S_ISREG(existing.st_mode) || !isCompanion(destination, existing.st_size))
            return "Could not locate the running NXKit Companion NRO";
    } else if (exists) {
        if (!replacement) return "A file or folder with this name already exists on the SD card";
        if (!S_ISREG(existing.st_mode)) return "The SD destination is a folder or another non-file item";
    }
    if (!makeDirectories(destination)) return "Could not create the SD destination folder";

    const auto dir = destination.substr(0, destination.find_last_of('/') + 1);
    const auto staged = dir + ".nxkit-" + std::to_string(armGetSystemTick()) + ".part";
    const int file = open(staged.c_str(), O_WRONLY | O_CREAT | O_EXCL, 0666);
    if (file < 0) return "Could not create the temporary file on the SD card";

    Sha256Context hash{};
    if (update) sha256ContextCreate(&hash);
    std::string error;
    std::vector<u8> bytes(copyChunkSize);
    uint64_t offset = 0;
    while (progress(offset) && offset < size) {
        const auto count = static_cast<size_t>(std::min<uint64_t>(bytes.size(), size - offset));
        const auto received = source.readSequential(bytes.data(), offset, count, size);
        if (received == 0) {
            error = "Could not read file data from NXKit";
            break;
        }
        if (!writeAll(file, bytes.data(), received)) {
            error = "Could not write to the SD card";
            break;
        }
        if (update) sha256ContextUpdate(&hash, bytes.data(), received);
        offset += received;
    }
    if (error.empty() && (offset != size || !progress(offset))) error = "File transfer canceled";
    finishFile(file, error);
    if (error.empty() && update && (!digestMatches(hash, updateDigest) || !isCompanion(staged, size)))
        error = "The received file is not a valid NXKit Companion update";
    if (error.empty() && replacement && !progress(offset)) error = "File transfer canceled";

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
        } else {
            error = publishFile(staged, destination, replacement);
        }
    }
    if (!error.empty()) std::remove(staged.c_str());
    return error;
}

std::string receiveFolder(dbi::io::ContentSource& source, uint64_t size,
                          const std::string& relativePath, bool& archiveFailed,
                          const std::function<bool(uint64_t)>& progress,
                          const std::function<void()>& finalizing) {
    archiveFailed = false;
    if (!validPath(relativePath)) return "Invalid SD card path";
    if (size != source.size()) return "Folder size changed during transfer";
    const std::string destination = "sdmc:/" + relativePath;
    struct stat existing{};
    if (stat(destination.c_str(), &existing) == 0) return "The SD destination already exists";
    auto* fs = fsdevGetDeviceFileSystem("sdmc");
    if (!fs) return "Could not open the SD card";

    FolderStream stream(source);
    u8 archive = 0;
    if (!stream.read(&archive, sizeof archive) || archive > 1) return "Invalid folder header";
    if (!makeDirectories(destination)) return "Could not create the SD destination folder";
    const auto parent = destination.substr(0, destination.find_last_of('/') + 1);
    const auto staged = parent + ".nxkit-" + std::to_string(armGetSystemTick()) + ".part";
    if (mkdir(staged.c_str(), 0777) != 0) return "Could not create a temporary folder on the SD card";

    const auto extract = [&]() -> std::string {
        while (progress(stream.position())) {
            u8 lengthBytes[2], sizeBytes[8];
            if (!stream.read(lengthBytes, sizeof lengthBytes)) return "Could not read folder data from NXKit";
            const auto length = readLE(lengthBytes, sizeof lengthBytes);
            if (length == 0) {
                if (stream.position() != size) return "Unexpected data after the end of the folder";
                return progress(size) ? "" : "Folder transfer canceled";
            }
            if (relativePath.size() + 1 + length > 384) return "Invalid SD card path";
            std::string name(length, '\0');
            if (!stream.read(sizeBytes, sizeof sizeBytes) || !stream.read(name.data(), name.size()))
                return "Could not read folder data from NXKit";
            if (!validPath(name)) return "Invalid SD card path";
            const auto entrySize = readLE(sizeBytes, sizeof sizeBytes);
            const auto path = staged + '/' + name;
            if (entrySize == UINT64_MAX) {
                if (mkdir(path.c_str(), 0777) != 0) return "Could not create a folder on the SD card";
            } else {
                if (entrySize > size - stream.position()) return "Invalid folder file size";
                auto error = stream.writeFile(path, entrySize, progress);
                if (!error.empty()) return error;
            }
        }
        return "Folder transfer canceled";
    };

    auto error = extract();
    if (error.empty()) {
        finalizing();
        // Keep the folder staged until every part is saved. The filesystem's
        // directory rename rejects an existing destination.
        if (R_SUCCEEDED(fsFsRenameDirectory(fs, staged.c_str() + 5, destination.c_str() + 5))) {
            archiveFailed = archive && R_FAILED(fsdevSetConcatenationFileAttribute(destination.c_str()));
            return {};
        }
        error = "The SD destination already exists or could not be saved";
    }
    if (R_FAILED(fsdevDeleteDirectoryRecursively(staged.c_str()))) error += ". Could not remove the temporary folder.";
    return error;
}

}
