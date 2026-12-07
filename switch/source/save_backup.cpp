#include "save_backup.h"

#include <switch.h>

#include <algorithm>
#include <array>
#include <cstdio>
#include <cstring>
#include <set>
#include <vector>

namespace nxkit {
namespace {

constexpr std::string_view magic = "NXKSAVE1";
constexpr uint32_t maxSaves = 32768;
constexpr uint32_t maxEntries = 200000;
constexpr uint64_t maxSize = uint64_t{1} << 50;
constexpr uint64_t directoryEntry = UINT64_MAX;
constexpr size_t chunkSize = 512 * 1024;

std::string hex64(uint64_t value) {
    char hex[17];
    std::snprintf(hex, sizeof hex, "%016llx", static_cast<unsigned long long>(value));
    return hex;
}

std::string profileId(AccountUid uid) {
    return hex64(uid.uid[0]) + hex64(uid.uid[1]);
}

bool sameProfile(AccountUid a, AccountUid b) {
    return a.uid[0] == b.uid[0] && a.uid[1] == b.uid[1];
}

bool isHex(std::string_view id, size_t length) {
    return id.size() == length && id.find_first_not_of("0123456789abcdef") == std::string_view::npos;
}

struct Profile {
    AccountUid uid;
    std::string name;
};

Result readProfiles(std::vector<Profile>& profiles) {
    auto rc = accountInitialize(AccountServiceType_System);
    if (R_FAILED(rc)) return rc;
    AccountUid ids[ACC_USER_LIST_SIZE]{};
    s32 count = 0;
    rc = accountListAllUsers(ids, ACC_USER_LIST_SIZE, &count);
    if (R_SUCCEEDED(rc)) {
        for (s32 i = 0; i < std::min<s32>(count, ACC_USER_LIST_SIZE); ++i) {
            if (!accountUidIsValid(&ids[i])) continue;
            AccountProfile handle{};
            AccountProfileBase base{};
            std::string name;
            if (R_SUCCEEDED(accountGetProfile(&handle, ids[i]))) {
                if (R_SUCCEEDED(accountProfileGet(&handle, nullptr, &base)))
                    name.assign(base.nickname, strnlen(base.nickname, sizeof base.nickname));
                accountProfileClose(&handle);
            }
            for (auto& c : name) if (static_cast<unsigned char>(c) < ' ' || c == '\x7f') c = ' ';
            profiles.push_back({ids[i], std::move(name)});
        }
    }
    accountExit();
    return rc;
}

Result listSaves(std::vector<FsSaveDataInfo>& saves) {
    FsSaveDataInfoReader reader{};
    auto rc = fsOpenSaveDataInfoReader(&reader, FsSaveDataSpaceId_User);
    if (R_FAILED(rc)) return rc;
    do {
        FsSaveDataInfo entries[16]{};
        s64 count = 0;
        rc = fsSaveDataInfoReaderRead(&reader, entries, std::size(entries), &count);
        if (R_FAILED(rc) || count <= 0) break;
        for (s64 i = 0; i < count; ++i) {
            const auto& entry = entries[i];
            if (entry.save_data_rank != FsSaveDataRank_Primary || entry.save_data_index != 0 ||
                !entry.application_id || entry.system_save_data_id != 0) continue;
            const bool account = accountUidIsValid(&entry.uid);
            if (entry.save_data_type != (account ? FsSaveDataType_Account : FsSaveDataType_Device)) continue;
            saves.push_back(entry);
            if (saves.size() > maxSaves) break;
        }
    } while (saves.size() <= maxSaves);
    fsSaveDataInfoReaderClose(&reader);
    return rc;
}

std::string errorCode(std::string_view message, Result rc) {
    char code[24];
    std::snprintf(code, sizeof code, " (0x%08x)", rc);
    return std::string(message) + code;
}

FsSaveDataAttribute attribute(uint64_t title, AccountUid uid) {
    FsSaveDataAttribute result{};
    result.application_id = title;
    result.uid = uid;
    result.save_data_type = accountUidIsValid(&uid) ? FsSaveDataType_Account : FsSaveDataType_Device;
    result.save_data_rank = FsSaveDataRank_Primary;
    return result;
}

void store(uint8_t* bytes, size_t length, uint64_t value) {
    for (size_t i = 0; i < length; ++i) bytes[i] = static_cast<uint8_t>(value >> (8 * i));
}

uint64_t load(const uint8_t* bytes, size_t length) {
    uint64_t value = 0;
    for (size_t i = 0; i < length; ++i) value |= uint64_t(bytes[i]) << (8 * i);
    return value;
}

bool validPath(std::string_view path) {
    if (path.empty() || path.size() >= FS_MAX_PATH - 1 ||
        path.find_first_of(std::string_view("\\:\0", 3)) != std::string_view::npos) return false;
    while (true) {
        const auto slash = path.find('/');
        const auto part = path.substr(0, slash);
        if (part.empty() || part == "." || part == "..") return false;
        if (slash == std::string_view::npos) return true;
        path.remove_prefix(slash + 1);
    }
}

class ExportStream {
public:
    ExportStream(SessionClient& http, const std::string& job) : http_(http), endpoint_(job + "/backup/") {
        chunk_.reserve(chunkSize);
        sha256ContextCreate(&archiveHash_);
    }

    bool write(const void* data, size_t size) {
        if (size > maxSize - position()) return false;
        if (hashSave_) sha256ContextUpdate(&saveHash_, data, size);
        sha256ContextUpdate(&archiveHash_, data, size);
        auto* bytes = static_cast<const char*>(data);
        while (size > 0) {
            const auto count = std::min(size, chunkSize - chunk_.size());
            chunk_.append(bytes, count);
            bytes += count;
            size -= count;
            if (chunk_.size() == chunkSize && !flush()) return false;
        }
        return true;
    }

    bool flush() {
        if (chunk_.empty()) return true;
        std::string reply;
        long code = 0;
        if (!http_.post(endpoint_ + std::to_string(sent_), chunk_, "Content-Type: application/octet-stream",
                        nullptr, reply, code) || code != 204) {
            error = reply.empty() ? "Could not send backup data to NXKit" : reply.substr(0, 200);
            return false;
        }
        sent_ += chunk_.size();
        chunk_.clear();
        return true;
    }

    void beginSave() {
        sha256ContextCreate(&saveHash_);
        hashSave_ = true;
    }

    bool endSave() {
        const uint8_t end[2]{};
        if (!write(end, sizeof end)) return false;
        uint8_t digest[32];
        sha256ContextGetHash(&saveHash_, digest);
        hashSave_ = false;
        return write(digest, sizeof digest);
    }

    uint64_t position() const { return sent_ + chunk_.size(); }

    std::string archiveDigest() {
        uint8_t digest[32];
        sha256ContextGetHash(&archiveHash_, digest);
        constexpr char hex[] = "0123456789abcdef";
        std::string text;
        for (const auto byte : digest) {
            text += hex[byte >> 4];
            text += hex[byte & 15];
        }
        return text;
    }

    std::string error;

private:
    SessionClient& http_;
    const std::string endpoint_;
    std::string chunk_;
    uint64_t sent_ = 0;
    Sha256Context archiveHash_{}, saveHash_{};
    bool hashSave_ = false;
};

class RestoreStream {
public:
    RestoreStream(dbi::http::HttpFileSource& source) : source_(source), chunk_(chunkSize) {}

    bool read(void* data, size_t size) {
        if (size > source_.size() - offset_) return false;
        auto* bytes = static_cast<uint8_t*>(data);
        while (size > 0) {
            if (offset_ == chunkStart_ + chunkLength_) {
                chunkStart_ = offset_;
                chunkLength_ = std::min<uint64_t>(chunk_.size(), source_.size() - offset_);
                if (source_.read(chunk_.data(), offset_, chunkLength_) != chunkLength_) return false;
            }
            const auto index = static_cast<size_t>(offset_ - chunkStart_);
            const auto count = std::min(size, chunkLength_ - index);
            std::memcpy(bytes, chunk_.data() + index, count);
            if (hashSave_) sha256ContextUpdate(&hash_, bytes, count);
            bytes += count;
            offset_ += count;
            size -= count;
        }
        return true;
    }

    void beginSave() {
        sha256ContextCreate(&hash_);
        hashSave_ = true;
    }

    bool verifySave() {
        uint8_t expected[32], actual[32];
        sha256ContextGetHash(&hash_, actual);
        hashSave_ = false;
        return read(expected, sizeof expected) && std::memcmp(expected, actual, sizeof actual) == 0;
    }

    uint64_t position() const { return offset_; }
    uint64_t size() const { return source_.size(); }

private:
    dbi::http::HttpFileSource& source_;
    std::vector<uint8_t> chunk_;
    uint64_t offset_ = 0, chunkStart_ = 0;
    size_t chunkLength_ = 0;
    Sha256Context hash_{};
    bool hashSave_ = false;
};

std::string exportTree(FsFileSystem& fs, ExportStream& stream, const std::function<bool()>& progress) {
    std::vector<std::string> pending{"/"};
    std::vector<uint8_t> buffer(256 * 1024);
    size_t count = 0;
    while (!pending.empty()) {
        auto folder = std::move(pending.back());
        pending.pop_back();
        FsDir dir{};
        auto rc = fsFsOpenDirectory(&fs, folder.c_str(), FsDirOpenMode_ReadDirs | FsDirOpenMode_ReadFiles, &dir);
        if (R_FAILED(rc)) return errorCode("Could not open a save directory", rc);
        std::string error;
        while (error.empty()) {
            if (!progress()) {
                error = "Save export interrupted";
                break;
            }
            FsDirectoryEntry entry{};
            s64 read = 0;
            rc = fsDirRead(&dir, &read, 1, &entry);
            if (R_FAILED(rc)) error = errorCode("Could not read a save directory", rc);
            if (R_FAILED(rc) || read == 0) break;
            std::string path = folder == "/" ? folder : folder + '/';
            path.append(entry.name, strnlen(entry.name, sizeof entry.name));
            const auto name = std::string_view(path).substr(1);
            const bool directory = entry.type == FsDirEntryType_Dir;
            if (!validPath(name) || ++count > maxEntries || (!directory &&
                (entry.type != FsDirEntryType_File || entry.file_size < 0 || uint64_t(entry.file_size) > maxSize))) {
                error = "Unsupported entry in save data";
                break;
            }
            uint8_t header[10];
            store(header, 2, name.size());
            store(header + 2, 8, directory ? directoryEntry : static_cast<uint64_t>(entry.file_size));
            if (!stream.write(header, sizeof header) || !stream.write(name.data(), name.size())) {
                error = "Could not send a save entry";
                break;
            }
            if (directory) {
                pending.push_back(std::move(path));
                continue;
            }
            FsFile file{};
            rc = fsFsOpenFile(&fs, path.c_str(), FsOpenMode_Read, &file);
            if (R_FAILED(rc)) {
                error = errorCode("Could not open a save file", rc);
                break;
            }
            for (s64 offset = 0; offset < entry.file_size;) {
                if (!progress()) {
                    error = "Save export interrupted";
                    break;
                }
                const auto length = std::min<uint64_t>(buffer.size(), entry.file_size - offset);
                u64 available = 0;
                rc = fsFileRead(&file, offset, buffer.data(), length, FsReadOption_None, &available);
                if (R_FAILED(rc) || available != length) {
                    error = errorCode("Could not read a save file", rc);
                    break;
                }
                if (!stream.write(buffer.data(), length)) {
                    error = "Could not send a save file";
                    break;
                }
                offset += length;
            }
            fsFileClose(&file);
        }
        fsDirClose(&dir);
        if (!error.empty()) return error;
    }
    return {};
}

std::string restoreTree(FsFileSystem& fs, RestoreStream& stream, const std::function<bool()>& progress) {
    auto rc = fsFsCleanDirectoryRecursively(&fs, "/");
    if (R_FAILED(rc)) return errorCode("Could not replace the contents of the save", rc);
    std::vector<uint8_t> buffer(256 * 1024);
    for (uint32_t count = 0; progress(); ++count) {
        uint8_t header[10];
        if (!stream.read(header, 2)) break;
        const auto length = load(header, 2);
        if (length == 0) return stream.verifySave() ? std::string{} : "Save checksum mismatch";
        if (length >= FS_MAX_PATH - 1 || count >= maxEntries || !stream.read(header + 2, 8)) break;
        std::string path(length + 1, '/');
        if (!stream.read(path.data() + 1, length) || !validPath(std::string_view(path).substr(1))) break;
        const auto size = load(header + 2, 8);
        if (size == directoryEntry) {
            rc = fsFsCreateDirectory(&fs, path.c_str());
            if (R_FAILED(rc)) return errorCode("Could not create a save directory", rc);
            continue;
        }
        if (size > maxSize || size > stream.size() - stream.position()) break;
        rc = fsFsCreateFile(&fs, path.c_str(), size, 0);
        if (R_FAILED(rc)) return errorCode("Could not create a save file", rc);
        FsFile file{};
        rc = fsFsOpenFile(&fs, path.c_str(), FsOpenMode_Write, &file);
        if (R_FAILED(rc)) return errorCode("Could not open a save file for writing", rc);
        std::string error;
        for (uint64_t offset = 0; offset < size;) {
            const auto length = std::min<uint64_t>(buffer.size(), size - offset);
            if (!progress() || !stream.read(buffer.data(), length)) {
                error = "Could not read the backup from NXKit";
                break;
            }
            rc = fsFileWrite(&file, offset, buffer.data(), length, FsWriteOption_None);
            if (R_FAILED(rc)) {
                error = errorCode("Could not write a save file", rc);
                break;
            }
            offset += length;
        }
        if (error.empty() && R_FAILED(rc = fsFileFlush(&file))) error = errorCode("Could not flush a save file", rc);
        fsFileClose(&file);
        if (!error.empty()) return error;
    }
    return "Could not read a complete save from the backup";
}

std::string saveCreationInfo(const FsSaveDataAttribute& attr, uint64_t dataSize, uint64_t journalSize,
                             FsSaveDataCreationInfo& creation) {
    auto rc = nsInitialize();
    if (R_FAILED(rc)) return errorCode("Could not read the title's save settings", rc);
    auto control = std::make_unique<NsApplicationControlData>();
    u64 received = 0;
    rc = nsGetApplicationControlData(NsApplicationControlSource_Storage, attr.application_id,
                                     control.get(), sizeof *control, &received);
    nsExit();
    if (R_FAILED(rc) || received < sizeof(NacpStruct))
        return "Install the title and create its save on this Switch, then try again";
    const auto& nacp = control->nacp;
    const bool account = attr.save_data_type == FsSaveDataType_Account;
    const auto baseData = account ? nacp.user_account_save_data_size : nacp.device_save_data_size;
    const auto baseJournal = account ? nacp.user_account_save_data_journal_size : nacp.device_save_data_journal_size;
    const auto maxData = account ? nacp.user_account_save_data_size_max : nacp.device_save_data_size_max;
    const auto maxJournal = account ? nacp.user_account_save_data_journal_size_max : nacp.device_save_data_journal_size_max;
    if (!baseData || baseData > maxSize || baseJournal > maxSize ||
        dataSize > std::max(baseData, maxData) || journalSize > std::max(baseJournal, maxJournal))
        return "Create a compatible save in the title on this Switch, then try again";
    creation.save_data_space_id = FsSaveDataSpaceId_User;
    creation.save_data_size = std::max(baseData, dataSize);
    creation.journal_size = std::max(baseJournal, journalSize);
    creation.owner_id = nacp.save_data_owner_id;
    return {};
}

std::string createSave(const FsSaveDataAttribute& attr, uint64_t dataSize, uint64_t journalSize) {
    FsSaveDataCreationInfo creation{};
    auto error = saveCreationInfo(attr, dataSize, journalSize, creation);
    if (!error.empty()) return error;
    FsSaveDataMetaInfo meta{};
    if (attr.save_data_type == FsSaveDataType_Account) {
        meta.type = FsSaveDataMetaType_Thumbnail;
        meta.size = 0x40060;
    }
    const auto rc = fsCreateSaveDataFileSystem(&attr, &creation, &meta);
    return R_SUCCEEDED(rc) ? std::string{} : errorCode("Could not create the title's save", rc);
}

std::string extendSave(const FsSaveDataAttribute& attr, u64 saveId, uint64_t dataSize, uint64_t journalSize) {
    if (!dataSize && !journalSize) return {};
    FsSaveDataExtraData extra{};
    auto rc = fsReadSaveDataFileSystemExtraDataBySaveDataSpaceId(&extra, sizeof extra, FsSaveDataSpaceId_User, saveId);
    if (R_FAILED(rc)) return errorCode("Could not check the target save size", rc);
    if (extra.data_size >= static_cast<s64>(dataSize) && extra.journal_size >= static_cast<s64>(journalSize)) return {};
    FsSaveDataCreationInfo allowed{};
    auto error = saveCreationInfo(attr, dataSize, journalSize, allowed);
    if (!error.empty()) return error;
    rc = fsExtendSaveDataFileSystem(FsSaveDataSpaceId_User, saveId, std::max(extra.data_size, allowed.save_data_size),
                                   std::max(extra.journal_size, allowed.journal_size));
    return R_SUCCEEDED(rc) ? std::string{} : errorCode("Could not extend the target save", rc);
}

} // namespace

std::string saveInventory() {
    std::vector<Profile> profiles;
    auto rc = readProfiles(profiles);
    if (R_FAILED(rc)) return "error\t" + errorCode("Could not list Switch users", rc);
    std::vector<FsSaveDataInfo> saves;
    rc = listSaves(saves);
    if (R_FAILED(rc)) return "error\t" + errorCode("Could not list Switch saves", rc);
    if (saves.size() > maxSaves) return "error\tToo many saves to list";
    std::string result = "ok\n";
    for (const auto& user : profiles) result += "profile\t" + profileId(user.uid) + '\t' + user.name + '\n';
    for (const auto& save : saves) result += "save\t" + hex64(save.application_id) + '\t' + profileId(save.uid) + '\n';
    return result;
}

SaveResult exportSaves(SessionClient& http, const std::string& job, std::string_view filters, const SaveProgress& progress) {
    SaveResult result;
    const auto space = filters.find(' ');
    const auto title = filters.substr(0, space);
    const auto profile = space == std::string_view::npos ? std::string_view{} : filters.substr(space + 1);
    if ((title != "*" && !isHex(title, 16)) || (profile != "*" && !isHex(profile, 32))) {
        result.error = "Invalid save export selection";
        return result;
    }
    std::vector<FsSaveDataInfo> saves;
    auto rc = listSaves(saves);
    if (R_FAILED(rc) || saves.size() > maxSaves) {
        result.error = errorCode("Could not list Switch saves", rc);
        return result;
    }
    saves.erase(std::remove_if(saves.begin(), saves.end(), [&](const auto& save) {
        return (title != "*" && title != hex64(save.application_id)) || (profile != "*" && profile != profileId(save.uid));
    }), saves.end());
    if (saves.empty()) {
        result.error = "There are no saves matching this selection";
        return result;
    }
    ExportStream stream(http, job);
    uint8_t count[4];
    store(count, sizeof count, saves.size());
    stream.write(magic.data(), magic.size());
    stream.write(count, sizeof count);
    for (const auto& save : saves) {
        const auto id = hex64(save.application_id);
        const auto update = [&] { return progress(stream.position(), result.completed, saves.size(), id); };
        if (!update()) {
            result.error = "Save export interrupted";
            return result;
        }
        const auto attr = attribute(save.application_id, save.uid);
        FsFileSystem fs{};
        rc = hosversionAtLeast(2, 0, 0) ? fsOpenReadOnlySaveDataFileSystem(&fs, FsSaveDataSpaceId_User, &attr) :
                                         fsOpenSaveDataFileSystem(&fs, FsSaveDataSpaceId_User, &attr);
        if (R_FAILED(rc)) {
            result.error = errorCode("Could not open save " + id + " for export. Close the title and try again", rc);
            return result;
        }
        FsSaveDataExtraData extra{};
        fsReadSaveDataFileSystemExtraDataBySaveDataSpaceId(&extra, sizeof extra, FsSaveDataSpaceId_User, save.save_data_id);
        uint8_t metadata[40];
        store(metadata, 8, save.application_id);
        store(metadata + 8, 8, save.uid.uid[0]);
        store(metadata + 16, 8, save.uid.uid[1]);
        store(metadata + 24, 8, std::clamp<s64>(extra.data_size, 0, maxSize));
        store(metadata + 32, 8, std::clamp<s64>(extra.journal_size, 0, maxSize));
        stream.beginSave();
        result.error = stream.write(metadata, sizeof metadata) ? exportTree(fs, stream, update) : "Could not send save metadata";
        fsFsClose(&fs);
        if (result.error.empty() && !stream.endSave()) result.error = "Could not finish sending a save";
        if (!result.error.empty()) {
            if (!stream.error.empty()) result.error = stream.error;
            return result;
        }
        ++result.completed;
    }
    if (!stream.flush()) {
        result.error = stream.error;
        return result;
    }
    result.bytes = stream.position();
    result.digest = stream.archiveDigest();
    return result;
}

SaveResult restoreSaves(dbi::http::HttpFileSource& source, uint64_t size, std::string_view profile, const SaveProgress& progress) {
    SaveResult result;
    if (!hosversionAtLeast(4, 0, 0)) {
        result.error = "Restoring saves requires Switch system version 4.0.0 or later";
        return result;
    }
    std::vector<Profile> profiles;
    const auto rc = readProfiles(profiles);
    if (R_FAILED(rc)) {
        result.error = errorCode("Could not list Switch users", rc);
        return result;
    }
    AccountUid override{};
    if (profile != "*") {
        const auto match = std::find_if(profiles.begin(), profiles.end(), [&](const auto& user) { return profileId(user.uid) == profile; });
        if (match == profiles.end()) {
            result.error = "The selected user is missing from this Switch";
            return result;
        }
        override = match->uid;
    }
    if (!source.probe() || source.size() != size || size > maxSize) {
        result.error = "Could not open the verified backup from NXKit";
        return result;
    }
    RestoreStream stream(source);
    uint8_t header[12];
    if (!stream.read(header, sizeof header) || std::memcmp(header, magic.data(), magic.size()) != 0) {
        result.error = "Invalid backup header";
        return result;
    }
    const auto count = static_cast<uint32_t>(load(header + 8, 4));
    if (count == 0 || count > maxSaves) {
        result.error = "Invalid number of saves in the backup";
        return result;
    }
    std::vector<FsSaveDataInfo> existing;
    auto listResult = listSaves(existing);
    if (R_FAILED(listResult) || existing.size() > maxSaves) {
        result.error = errorCode("Could not list Switch saves", listResult);
        return result;
    }
    std::set<std::string> targets;
    AccountUid original{};
    for (uint32_t i = 0; i < count; ++i) {
        stream.beginSave();
        uint8_t metadata[40];
        if (!stream.read(metadata, sizeof metadata)) {
            result.error = "Could not read save metadata";
            break;
        }
        const auto title = load(metadata, 8), dataSize = load(metadata + 24, 8), journalSize = load(metadata + 32, 8);
        AccountUid uid{{load(metadata + 8, 8), load(metadata + 16, 8)}};
        const auto id = hex64(title);
        if (!title || dataSize > maxSize || journalSize > maxSize) {
            result.error = "Invalid save metadata";
            break;
        }
        if (accountUidIsValid(&uid)) {
            if (accountUidIsValid(&override)) {
                if (accountUidIsValid(&original) && !sameProfile(uid, original)) {
                    result.error = "A backup for multiple users must be restored to its original users";
                    break;
                }
                original = uid;
                uid = override;
            } else if (std::none_of(profiles.begin(), profiles.end(), [&](const auto& user) { return sameProfile(user.uid, uid); })) {
                result.error = "A user in the backup is missing from this Switch";
                break;
            }
        }
        const auto update = [&] { return progress(stream.position(), result.completed, count, id); };
        if (!update()) {
            result.error = "Save restore interrupted";
            break;
        }
        if (!targets.insert(id + profileId(uid)).second) {
            result.error = "Duplicate restore target";
            break;
        }
        const auto attr = attribute(title, uid);
        const auto target = std::find_if(existing.begin(), existing.end(), [&](const auto& save) {
            return save.application_id == title && sameProfile(save.uid, uid);
        });
        const bool create = target == existing.end();
        result.error = create ? createSave(attr, dataSize, journalSize) :
                                extendSave(attr, target->save_data_id, dataSize, journalSize);
        if (!result.error.empty()) {
            result.error = id + " · " + result.error;
            break;
        }
        FsFileSystem fs{};
        auto open = fsOpenSaveDataFileSystem(&fs, FsSaveDataSpaceId_User, &attr);
        if (R_SUCCEEDED(open)) {
            // Horizon publishes changes only when the save filesystem is committed.
            result.error = restoreTree(fs, stream, update);
            if (result.error.empty() && i + 1 == count && stream.position() != size)
                result.error = "Unexpected data after the last save";
            if (result.error.empty() && !update()) result.error = "Save restore interrupted";
            if (result.error.empty()) {
                const auto commit = fsFsCommit(&fs);
                if (R_FAILED(commit)) result.error = errorCode("Could not commit the restored save", commit);
            }
            fsFsClose(&fs);
        } else {
            result.error = errorCode("Could not open the target save. Close the title and try again", open);
        }
        if (!result.error.empty()) {
            if (create && R_FAILED(fsDeleteSaveDataFileSystemBySaveDataAttribute(FsSaveDataSpaceId_User, &attr)))
                result.error += ". An empty save may remain.";
            result.error = id + " · " + result.error;
            break;
        }
        ++result.completed;
    }
    result.bytes = stream.position();
    return result;
}

} // namespace nxkit
