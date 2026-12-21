// installer.h - the NSP install sequence, reconstructed clean-room from the
// behavioral description of dbi_install_run in docs/ARCHITECTURE.md (NOT from
// decompiled code).
//
// The installer drives an abstract InstallBackend (the ncm/es operations) so the
// algorithm is testable; a real libnx-ncm backend is a separate implementation.
#pragma once
#include <cstdint>
#include <string>
#include <array>
#include <vector>
#include "../crypto/ncz.h"
#include "../io/content_source.h"

namespace dbi::install {

using ContentId = std::array<uint8_t, 16>;   // NCA id (16 bytes)
using ContentDigest = std::array<uint8_t, 32>;

// Storage target (mirrors ncm StorageId).
enum class StorageId : uint8_t { NandUser = 4, SdCard = 5 };

// The set of operations the installer performs, abstracted from libnx ncm/es.
struct InstallObserver;

class InstallBackend {
public:
    virtual ~InstallBackend() = default;
    virtual bool open(StorageId storage) = 0;
    // ncm placeholder lifecycle
    virtual bool hasContent(const ContentId&, bool& exists) { exists = false; return true; }
    virtual bool freeSpace(uint64_t&) { return false; }
    virtual bool generatePlaceHolderId(ContentId& outPlaceHolder) = 0;
    virtual bool createPlaceHolder(const ContentId& contentId, const ContentId& placeHolder, uint64_t size) = 0;
    virtual bool writePlaceHolder(const ContentId& placeHolder, uint64_t offset, const void* data, size_t len) = 0;
    virtual bool checkExistingContent(const ContentId& contentId, uint64_t size,
                                      const ContentDigest& digest, InstallObserver* observer) = 0;
    // A non-null digest must match the bytes written to the placeholder.
    virtual bool registerContent(const ContentId& contentId, const ContentId& placeHolder,
                                 const ContentDigest* digest) = 0;
    // es ticket import
    virtual bool importTicket(const void* tik, size_t tikLen, const void* cert, size_t certLen) = 0;
    // Queue the NCM metadata blob for commit. Staging must not write to storage.
    virtual bool stageContentMeta(uint64_t id, uint32_t version, uint8_t type,
                                const void* blob, size_t blobLen) = 0;
    // Read a registered Meta NCA via the console's content filesystem.
    // This lets the system handle NCA decryption without an exported key file.
    virtual bool readContentMeta(const ContentId&, std::vector<uint8_t>&) { return false; }
    virtual bool commit() = 0;
    // Whether the committed content was also published to the home menu.
    virtual bool applicationRecordPublished() const { return true; }
    // Undo this attempt's provisional storage writes after a failed phase.
    // Backends with no persistent side effects may leave the default no-op.
    virtual bool rollback() { return true; }
    virtual void closeStorage() = 0;
};

// The install starts with Meta NCA registration, then CNMT-guided content writes,
// ticket import, metadata publication, and commit. WriteNca and ContentMeta can
// occur more than once; failedPhase identifies the operation that aborted.
enum class Phase { Parse, WriteNca, VerifyNca, ImportTicket, ContentMeta, Commit };
const char* phaseName(Phase p);

// Optional observer the installer notifies at each phase boundary and on failure.
// Default no-op; main.cpp wires one that forwards to dbi::log. Keeping it an
// abstract hook keeps the install core free of any console/log dependency.
struct InstallObserver {
    virtual ~InstallObserver() = default;
    virtual void onPhase(Phase, const char*) {}   // entering / progressing a phase
    virtual void onBytesProcessed(uint64_t, uint64_t) {} // bytes written or verified in the current NCA
    // Called once, before installing game content or importing tickets.
    virtual bool confirmFirmware(uint32_t required) = 0;
    virtual void onContentPlan(uint64_t, size_t) {} // bytes and count referenced by the CNMTs
    virtual void onContentComplete(uint64_t) {} // one referenced NCA registered or verified
    // Checked before importing tickets. After that point, finish the commit or recover.
    virtual bool shouldCancel() { return false; }
    virtual void onError(Phase, const char*) {}   // failure in a phase
};

struct InstallResult {
    bool ok = false;
    bool cancelled = false;
    bool recordPublished = false; // meaningful only when ok == true
    bool storageRestored = true;  // on failure; does not include imported tickets
    int ncasWritten = 0;
    int ncasReused = 0;
    int ncasSkipped = 0; // packaged NCA absent from installed CNMT records
    int ticketsImported = 0;
    int metasStaged = 0;
    Phase failedPhase = Phase::Parse;   // meaningful only when ok == false
    std::string error;
    crypto::NczTimings nczTimings;
};

class Installer {
public:
    explicit Installer(InstallBackend& backend) : backend_(backend) {}

    // Optional progress/error observer (see InstallObserver). Default: none.
    void setObserver(InstallObserver* obs) { obs_ = obs; }

    // Read an NSP, NSZ, XCI, or XCZ from the source: register Meta NCAs,
    // read CNMTs, write referenced content, import tickets, then commit metadata.
    InstallResult installPackage(io::ContentSource& nsp, StorageId storage, uint32_t firmware);

private:
    InstallBackend& backend_;
    InstallObserver* obs_ = nullptr;
};

// Parse a 16-hex-char NCA filename prefix (e.g. "<32hex>.nca") into a ContentId.
bool parseContentId(const std::string& name, ContentId& out);

} // namespace dbi::install
