// ncm_backend.cpp - real libnx ncm + custom es IPC InstallBackend. See ncm_backend.h.
#include "ncm_backend.h"
#include "record_id.h"
#include "../../control_cache.h"
#include "../log/log.h"
#include <switch.h>
#include <cstdio>
#include <cstring>
#include <map>
#include <algorithm>

namespace dbi::install {

using Clock = std::chrono::steady_clock;

static_assert(static_cast<int>(StorageId::NandUser) == NcmStorageId_BuiltInUser);
static_assert(static_cast<int>(StorageId::SdCard) == NcmStorageId_SdCard);

static NcmContentId    toContentId(const ContentId& a)    { NcmContentId c;    std::memcpy(c.c, a.data(), 16); return c; }
static NcmPlaceHolderId toPlaceHolderId(const ContentId& a){ NcmPlaceHolderId p; std::memcpy(&p.uuid, a.data(), 16); return p; }

namespace {
NcmContentMetaKey toNcmKey(const MetaKey& key) {
    return {key.id, key.version, key.type, NcmContentInstallType_Full, {}};
}

struct NcmMetaStore {
    NcmContentMetaDatabase* db;

    bool read(const MetaKey& address, MetaSnapshot& value) {
        value.reset();
        const auto key = toNcmKey(address);
        bool has = false;
        Result rc = ncmContentMetaDatabaseHas(db, &has, &key);
        if (R_FAILED(rc)) { dbi::log::result("ncm", "contentMetaDatabaseHas", rc); return false; }
        if (!has) return true;
        u64 size = 0, read = 0;
        rc = ncmContentMetaDatabaseGetSize(db, &size, &key);
        if (R_FAILED(rc)) { dbi::log::result("ncm", "contentMetaDatabaseGetSize", rc); return false; }
        if (!size || size > MetaTransaction::maxValueSize) return false;
        value.emplace(size);
        rc = ncmContentMetaDatabaseGet(db, &key, &read, value->data(), value->size());
        if (R_FAILED(rc)) dbi::log::result("ncm", "contentMetaDatabaseGet", rc);
        return R_SUCCEEDED(rc) && read == size;
    }

    bool write(const MetaKey& address, const MetaBytes& value) {
        const auto key = toNcmKey(address);
        Result rc = ncmContentMetaDatabaseSet(db, &key, value.data(), value.size());
        dbi::log::result("ncm", "contentMetaDatabaseSet", rc);
        return R_SUCCEEDED(rc);
    }

    bool remove(const MetaKey& address) {
        const auto key = toNcmKey(address);
        Result rc = ncmContentMetaDatabaseRemove(db, &key);
        dbi::log::result("rollback", "contentMetaDatabaseRemove", rc);
        return R_SUCCEEDED(rc);
    }

    bool flush() {
        Result rc = ncmContentMetaDatabaseCommit(db);
        dbi::log::result("ncm", "contentMetaDatabaseCommit", rc);
        return R_SUCCEEDED(rc);
    }
};
} // namespace

bool NcmBackend::open(StorageId storage) {
    pending_.clear();
    metas_.clear();
    recordPublished_ = false;
    writeCount_ = 0;
    bytesWritten_ = 0;
    writeTime_ = hashTime_ = {};
    Result rc = ncmInitialize();
    dbi::log::result("ncm", "ncmInitialize", rc);
    if (R_FAILED(rc)) return false;
    storageId_ = (int)storage;
    auto* cs = new NcmContentStorage{};
    auto* db = new NcmContentMetaDatabase{};
    rc = ncmOpenContentStorage(cs, (NcmStorageId)storageId_);
    dbi::log::result("ncm", "openContentStorage", rc);
    if (R_FAILED(rc)) { delete cs; delete db; ncmExit(); return false; }
    rc = ncmOpenContentMetaDatabase(db, (NcmStorageId)storageId_);
    dbi::log::result("ncm", "openContentMetaDatabase", rc);
    if (R_FAILED(rc)) { ncmContentStorageClose(cs); delete cs; delete db; ncmExit(); return false; }
    cs_ = cs; db_ = db; open_ = true;
    return true;
}

bool NcmBackend::generatePlaceHolderId(ContentId& out) {
    NcmPlaceHolderId ph;
    Result rc = ncmContentStorageGeneratePlaceHolderId((NcmContentStorage*)cs_, &ph);
    if (R_FAILED(rc)) { dbi::log::result("ncm", "generatePlaceHolderId", rc); return false; }
    std::memcpy(out.data(), &ph.uuid, 16);
    return true;
}

bool NcmBackend::hasContent(const ContentId& cid, bool& exists) {
    NcmContentId c = toContentId(cid);
    Result rc = ncmContentStorageHas((NcmContentStorage*)cs_, &exists, &c);
    if (R_FAILED(rc)) dbi::log::result("ncm", "hasContent", rc);
    return R_SUCCEEDED(rc);
}

bool NcmBackend::freeSpace(uint64_t& available) {
    s64 bytes = 0;
    if (!open_ || R_FAILED(ncmContentStorageGetFreeSpaceSize(static_cast<NcmContentStorage*>(cs_), &bytes)) || bytes < 0) return false;
    available = bytes;
    return true;
}

bool NcmBackend::createPlaceHolder(const ContentId& cid, const ContentId& ph, uint64_t size) {
    NcmContentId c = toContentId(cid); NcmPlaceHolderId p = toPlaceHolderId(ph);
    bool existed = false;
    Result hasRc = ncmContentStorageHas((NcmContentStorage*)cs_, &existed, &c);
    if (R_FAILED(hasRc)) { dbi::log::result("ncm", "hasContentBeforeInstall", hasRc); return false; }
    if (existed) { dbi::log::line("[ncm] content appeared during install; leaving existing data intact"); return false; }
    Result rc = ncmContentStorageCreatePlaceHolder((NcmContentStorage*)cs_, &c, &p, (s64)size);
    dbi::log::result("ncm", "createPlaceHolder", rc);
    if (R_SUCCEEDED(rc)) {
        pending_.push_back({cid, ph, false});
        sha256ContextCreate(&writeHash_);
    }
    return R_SUCCEEDED(rc);
}

bool NcmBackend::writePlaceHolder(const ContentId& ph, uint64_t offset, const void* data, size_t len) {
    NcmPlaceHolderId p = toPlaceHolderId(ph);
    // This runs for every content chunk, so log failures only.
    ++writeCount_;
    auto started = Clock::now();
    Result rc = ncmContentStorageWritePlaceHolder((NcmContentStorage*)cs_, &p, offset, data, len);
    writeTime_ += Clock::now() - started;
    if (R_FAILED(rc)) dbi::log::result("ncm", "writePlaceHolder", rc);
    else {
        bytesWritten_ += len;
        started = Clock::now();
        sha256ContextUpdate(&writeHash_, data, len);
        hashTime_ += Clock::now() - started;
    }
    return R_SUCCEEDED(rc);
}

bool NcmBackend::checkExistingContent(const ContentId& cid, uint64_t size,
                                      const ContentDigest& digest, InstallObserver* observer) {
    auto* cs = (NcmContentStorage*)cs_;
    NcmContentId c = toContentId(cid);
    s64 actualSize = 0;
    Result rc = ncmContentStorageGetSizeFromContentId(cs, &actualSize, &c);
    if (R_FAILED(rc)) { dbi::log::result("ncm", "getExistingContentSize", rc); return false; }
    if (actualSize < 0 || (uint64_t)actualSize != size) return false;
    Sha256Context hash;
    sha256ContextCreate(&hash);
    std::vector<uint8_t> buf(0x100000);
    if (observer) observer->onBytesProcessed(0, size);
    for (uint64_t offset = 0; offset < size;) {
        const size_t count = (size_t)std::min<uint64_t>(buf.size(), size - offset);
        rc = ncmContentStorageReadContentIdFile(cs, buf.data(), count, &c, (s64)offset);
        if (R_FAILED(rc)) { dbi::log::result("ncm", "readExistingContent", rc); return false; }
        sha256ContextUpdate(&hash, buf.data(), count);
        offset += count;
        if (observer) {
            observer->onBytesProcessed(offset, size);
            if (observer->shouldCancel()) return false;
        }
    }
    ContentDigest actual;
    sha256ContextGetHash(&hash, actual.data());
    return actual == digest;
}

bool NcmBackend::registerContent(const ContentId& cid, const ContentId& ph,
                                 const ContentDigest* digest) {
    if (digest) {
        ContentDigest actual;
        sha256ContextGetHash(&writeHash_, actual.data());
        if (actual != *digest) {
            dbi::log::line("[ncm] placeholder SHA-256 does not match CNMT");
            return false;
        }
    }
    NcmContentId c = toContentId(cid); NcmPlaceHolderId p = toPlaceHolderId(ph);
    Result rc = ncmContentStorageRegister((NcmContentStorage*)cs_, &c, &p);
    dbi::log::result("ncm", "registerContent", rc);
    if (R_SUCCEEDED(rc)) {
        for (auto& item : pending_) {
            if (item.placeholderId == ph) { item.registered = true; break; }
        }
    }
    return R_SUCCEEDED(rc);
}

bool NcmBackend::readContentMeta(const ContentId& contentId, std::vector<uint8_t>& out) {
    out.clear();
    if (!cs_) return false;
    NcmContentId id = toContentId(contentId);
    char contentPath[FS_MAX_PATH] = {};
    Result rc = ncmContentStorageGetPath((NcmContentStorage*)cs_, contentPath,
                                         sizeof contentPath, &id);
    if (R_FAILED(rc)) { dbi::log::result("cnmt", "contentStorageGetPath", rc); return false; }

    FsFileSystem fs{};
    rc = fsOpenFileSystem(&fs, FsFileSystemType_ContentMeta, contentPath);
    if (R_FAILED(rc)) { dbi::log::result("cnmt", "fsOpenFileSystem(ContentMeta)", rc); return false; }
    FsDir dir{};
    rc = fsFsOpenDirectory(&fs, "/", FsDirOpenMode_ReadFiles, &dir);
    if (R_FAILED(rc)) {
        dbi::log::result("cnmt", "fsFsOpenDirectory", rc);
        fsFsClose(&fs);
        return false;
    }
    char cnmtPath[FS_MAX_PATH] = {};
    for (;;) {
        FsDirectoryEntry entry{};
        s64 count = 0;
        rc = fsDirRead(&dir, &count, 1, &entry);
        if (R_FAILED(rc) || count == 0) break;
        size_t length = strnlen(entry.name, sizeof entry.name);
        if (length < 5 || length >= sizeof entry.name ||
            std::strcmp(entry.name + length - 5, ".cnmt")) continue;
        int written = std::snprintf(cnmtPath, sizeof cnmtPath, "/%s", entry.name);
        if (written < 0 || (size_t)written >= sizeof cnmtPath) cnmtPath[0] = 0;
        break;
    }
    if (R_FAILED(rc)) dbi::log::result("cnmt", "fsDirRead", rc);
    fsDirClose(&dir);
    if (R_FAILED(rc) || !cnmtPath[0]) { fsFsClose(&fs); return false; }

    FsFile file{};
    rc = fsFsOpenFile(&fs, cnmtPath, FsOpenMode_Read, &file);
    if (R_FAILED(rc)) {
        dbi::log::result("cnmt", "fsFsOpenFile", rc);
        fsFsClose(&fs);
        return false;
    }
    s64 length = 0;
    rc = fsFileGetSize(&file, &length);
    if (R_SUCCEEDED(rc) && length > 0 && length <= 8 * 1024 * 1024) {
        out.resize((size_t)length);
        u64 read = 0;
        rc = fsFileRead(&file, 0, out.data(), out.size(), FsReadOption_None, &read);
        if (R_FAILED(rc) || read != out.size()) out.clear();
    }
    if (R_FAILED(rc)) dbi::log::result("cnmt", "fsFileRead/GetSize", rc);
    fsFileClose(&file);
    fsFsClose(&fs);
    return !out.empty();
}

// es ImportTicket (switchbrew: service "es", cmd 1; two In MapAlias buffers).
bool NcmBackend::importTicket(const void* tik, size_t tikLen, const void* cert, size_t certLen) {
    Service es;
    Result rc = smGetService(&es, "es");
    if (R_FAILED(rc)) { dbi::log::result("es", "smGetService(es)", rc); return false; }
    // The installer pairs a .cert with each .tik when the NSP contains one.
    rc = serviceDispatch(&es, 1,
        .buffer_attrs = { SfBufferAttr_In | SfBufferAttr_HipcMapAlias,
                          SfBufferAttr_In | SfBufferAttr_HipcMapAlias },
        .buffers = { { tik, tikLen }, { cert, certLen } });
    dbi::log::result("es", "importTicket", rc);
    serviceClose(&es);
    return R_SUCCEEDED(rc);
}

bool NcmBackend::stageContentMeta(uint64_t id, uint32_t version, uint8_t type,
                                const void* blob, size_t blobLen) {
    return db_ && metas_.stage({id, version, type}, static_cast<const uint8_t*>(blob), blobLen);
}

// ns: PushApplicationRecord (IApplicationManagerInterface cmd 16) so the home menu
// shows the title. CLEAN-ROOM from the public ns:am IPC.
bool NcmBackend::pushApplicationRecords() {
    struct ContentStorageRecord { NcmContentMetaKey key; u8 storage_id; u8 padding[7]; };
    static_assert(sizeof(ContentStorageRecord) == 0x18, "ns record IPC layout changed");
    std::map<uint64_t, std::vector<ContentStorageRecord>> byApplication;
    for (const auto& record : metas_.records()) {
        const auto& meta = record.key;
        ContentStorageRecord rec{};
        rec.key = toNcmKey(meta);
        rec.storage_id = (u8)storageId_;
        byApplication[applicationIdForMeta(meta.id, meta.type)].push_back(rec);
    }
    if (byApplication.empty()) return false;

    Result rc = nsInitialize();
    dbi::log::result("ns", "nsInitialize", rc);
    if (R_FAILED(rc)) return false;
    Service am;
    rc = nsGetApplicationManagerInterface(&am);
    if (R_FAILED(rc)) { dbi::log::result("ns", "getApplicationManagerInterface", rc); nsExit(); return false; }

    bool allPublished = true;
    for (const auto& [appId, records] : byApplication) {
        struct { u8 last_modified_event; u64 application_id; } in{};
        in.last_modified_event = 3;   // "installed"
        in.application_id = appId;
        rc = serviceDispatchIn(&am, 16, in,
            .buffer_attrs = { SfBufferAttr_In | SfBufferAttr_HipcMapAlias },
            .buffers = { { records.data(), records.size() * sizeof(ContentStorageRecord) } });
        dbi::log::result("ns", "pushApplicationRecord", rc);
        if (R_FAILED(rc)) allPublished = false;
        else {
            dbi::log::line("[ns] pushApplicationRecord OK (appId=%016llx, metas=%zu)",
                           (unsigned long long)appId, records.size());
            nxkit::invalidateControlCache(am, appId);
        }
    }
    serviceClose(&am);
    nsExit();
    return allPublished;
}

bool NcmBackend::commit() {
    if (!db_) return false;
    NcmMetaStore store{static_cast<NcmContentMetaDatabase*>(db_)};
    if (!metas_.commit(store)) return false;
    // Register the application record so the title appears on the home menu.
    recordPublished_ = pushApplicationRecords(); // post-commit failure cannot be rolled back
    if (!recordPublished_) dbi::log::line("[ns] WARNING: content committed but home menu record was not updated");
    pending_.clear();
    metas_.clear();
    return true;
}

bool NcmBackend::rollback() {
    if (!cs_) return true;
    const bool metadataRestored = metas_.restored();
    bool complete = metadataRestored;
    if (!metadataRestored) dbi::log::line("[rollback] metadata restoration uncertain; keeping registered content");
    for (auto it = pending_.rbegin(); it != pending_.rend(); ++it) {
        if (it->registered) {
            if (!metadataRestored) continue;
            NcmContentId c = toContentId(it->contentId);
            Result rc = ncmContentStorageDelete((NcmContentStorage*)cs_, &c);
            dbi::log::result("rollback", "deleteNewContent", rc);
            if (R_FAILED(rc)) complete = false;
        } else {
            NcmPlaceHolderId p = toPlaceHolderId(it->placeholderId);
            Result rc = ncmContentStorageDeletePlaceHolder((NcmContentStorage*)cs_, &p);
            dbi::log::result("rollback", "deletePlaceHolder", rc);
            if (R_FAILED(rc)) complete = false;
        }
    }
    pending_.clear();
    metas_.clear();
    return complete;
}

void NcmBackend::closeStorage() {
    if (cs_) { ncmContentStorageClose((NcmContentStorage*)cs_); delete (NcmContentStorage*)cs_; cs_ = nullptr; }
    if (db_) { ncmContentMetaDatabaseClose((NcmContentMetaDatabase*)db_); delete (NcmContentMetaDatabase*)db_; db_ = nullptr; }
    if (open_) { ncmExit(); open_ = false; }
    pending_.clear();
    metas_.clear();
}

} // namespace dbi::install
