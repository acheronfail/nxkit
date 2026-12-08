// ncm_backend.h - a real libnx ncm/es implementation of InstallBackend.
//
// CLEAN-ROOM: written from the libnx ncm API + the public es IPC (switchbrew) and
// the install sequence in docs/ARCHITECTURE.md. Not derived from decompiled code.
//
// The registered Meta NCA is mounted with fsp-srv's ContentMeta filesystem so
// CNMT can be read through the console's own key handling without a key file.
#pragma once
#include "installer.h"
#include "meta_transaction.h"
#include <switch.h>
#include <vector>

namespace dbi::install {

class NcmBackend : public InstallBackend {
public:
    bool open(StorageId storage) override;
    bool hasContent(const ContentId& contentId, bool& exists) override;
    bool freeSpace(uint64_t& available) override;
    bool generatePlaceHolderId(ContentId& outPlaceHolder) override;
    bool createPlaceHolder(const ContentId& contentId, const ContentId& placeHolder, uint64_t size) override;
    bool writePlaceHolder(const ContentId& placeHolder, uint64_t offset, const void* data, size_t len) override;
    bool checkExistingContent(const ContentId& contentId, uint64_t size,
                              const ContentDigest& digest, InstallObserver* observer) override;
    bool registerContent(const ContentId& contentId, const ContentId& placeHolder,
                         const ContentDigest* digest) override;
    bool importTicket(const void* tik, size_t tikLen, const void* cert, size_t certLen) override;
    bool stageContentMeta(uint64_t id, uint32_t version, uint8_t type,
                        const void* blob, size_t blobLen) override;
    bool readContentMeta(const ContentId& contentId, std::vector<uint8_t>& out) override;
    bool commit() override;
    bool applicationRecordPublished() const override { return recordPublished_; }
    bool rollback() override;
    void closeStorage() override;
    size_t writeCount() const { return writeCount_; }
    uint64_t bytesWritten() const { return bytesWritten_; }
    std::chrono::steady_clock::duration writeTime() const { return writeTime_; }
    std::chrono::steady_clock::duration hashTime() const { return hashTime_; }

private:
    bool pushApplicationRecords();   // ns: make all affected titles visible to the home menu

    void* cs_ = nullptr;   // NcmContentStorage*       (opaque here)
    void* db_ = nullptr;   // NcmContentMetaDatabase*
    int   storageId_ = 0;
    bool  open_ = false;
    bool  recordPublished_ = false;
    MetaTransaction metas_;
    struct PendingContent {
        ContentId contentId;
        ContentId placeholderId;
        bool registered = false;
    };
    std::vector<PendingContent> pending_;
    Sha256Context writeHash_{};
    size_t writeCount_ = 0;
    uint64_t bytesWritten_ = 0;
    std::chrono::steady_clock::duration writeTime_{};
    std::chrono::steady_clock::duration hashTime_{};
};

} // namespace dbi::install
