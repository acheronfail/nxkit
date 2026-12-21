// installer.cpp - see installer.h. Clean-room install state machine.
#include "installer.h"
#include "../../firmware.h"
#include "../crypto/ncz.h"
#include "../fs/package.h"
#include "meta_builder.h"
#include <cctype>
#include <vector>
#include <cstring>
#include <algorithm>
#include <map>

namespace dbi::install {

namespace {
bool endsWith(const std::string& s, const char* suf) {
    size_t n = std::strlen(suf);
    return s.size() >= n && s.compare(s.size() - n, n, suf) == 0;
}
int hexNib(char c) {
    if (c >= '0' && c <= '9') return c - '0';
    if (c >= 'a' && c <= 'f') return c - 'a' + 10;
    if (c >= 'A' && c <= 'F') return c - 'A' + 10;
    return -1;
}
} // namespace

const char* phaseName(Phase p) {
    switch (p) {
        case Phase::Parse:        return "parse";
        case Phase::WriteNca:     return "write-nca";
        case Phase::VerifyNca:    return "verify-nca";
        case Phase::ImportTicket: return "import-ticket";
        case Phase::ContentMeta:  return "content-meta";
        case Phase::Commit:       return "commit";
    }
    return "?";
}

bool parseContentId(const std::string& name, ContentId& out) {
    // NCA files are named <32 lowercase hex>.nca / .cnmt.nca
    if (name.size() < 32) return false;
    for (int i = 0; i < 16; ++i) {
        int hi = hexNib(name[i * 2]), lo = hexNib(name[i * 2 + 1]);
        if (hi < 0 || lo < 0) return false;
        out[i] = uint8_t((hi << 4) | lo);
    }
    return true;
}

InstallResult Installer::installPackage(io::ContentSource& nsp, StorageId storage, uint32_t firmware) {
    InstallResult r;
    // `phase` tracks where we are; on a `goto fail` it still holds the phase we were
    // in, so r.failedPhase is set correctly at the fail label (no per-site edits).
    Phase phase = Phase::Parse;
    auto note = [&](Phase p, const char* detail) {
        phase = p;
        if (obs_) obs_->onPhase(p, detail);
    };
    auto cancelled = [&] {
        if (!r.cancelled && obs_ && obs_->shouldCancel()) r.cancelled = true;
        return r.cancelled;
    };
    // Declared before any `goto fail` so the jumps don't bypass its initialization.
    std::vector<uint8_t> scratch;
    {
    fs::Package package;
    // --- Phase 0: parse container ---
    note(Phase::Parse, "open container");
    if (cancelled()) goto fail;
    if (!package.open(nsp)) { r.error = "invalid NSP, NSZ, XCI, or XCZ package"; goto fail; }
    if (!backend_.open(storage)) { r.error = "ncm open storage failed"; goto fail; }

    auto verifyExisting = [&](const ContentId& id, const ContentRequirement& required, const char* detail) {
        note(Phase::VerifyNca, detail);
        if (cancelled()) return false;
        if (!backend_.checkExistingContent(id, required.size, required.digest, obs_)) {
            if (!cancelled()) r.error = "stored NCA failed CNMT verification";
            return false;
        }
        return true;
    };

    // Write one NCA through ncm. Meta NCAs are written first so Horizon can
    // decrypt their CNMT before we choose the remaining packaged content.
    auto writeNca = [&](const fs::Pfs0Entry& e, const ContentRequirement* required) -> bool {
        bool isNcz = endsWith(e.name, ".ncz");
        note(Phase::WriteNca, e.name.c_str());
        if (cancelled()) return false;
        ContentId cid{};
        if (!parseContentId(e.name, cid)) { r.error = "bad nca name: " + e.name; return false; }
        bool exists = false;
        if (!backend_.hasContent(cid, exists)) { r.error = "hasContent"; return false; }
        if (exists) {
            if (required && !verifyExisting(cid, *required, e.name.c_str())) return false;
            ++r.ncasReused;
            return true;
        }
        uint64_t ncaSize = isNcz ? crypto::nczReconstructedSize(nsp, e.offset, e.size) : e.size;
        if (ncaSize == 0) { r.error = "ncz size/section parse: " + e.name; return false; }
        if (required && ncaSize != required->size) { r.error = "NCA size differs from CNMT: " + e.name; return false; }
        uint64_t available = 0;
        if (backend_.freeSpace(available) && ncaSize > available) {
            r.error = "Not enough free space on the selected destination";
            return false;
        }
        ContentId ph;
        if (!backend_.generatePlaceHolderId(ph))                  { r.error = "genPlaceHolderId"; return false; }
        if (!backend_.createPlaceHolder(cid, ph, ncaSize))        { r.error = "createPlaceHolder"; return false; }
        struct PhSink : crypto::NcaWriteSink {
            PhSink(InstallBackend& be, const ContentId& ph, uint64_t size,
                   InstallObserver* observer, bool& cancelFlag)
                : be(be), ph(ph), size(size), observer(observer), cancelled(cancelFlag) {}
            InstallBackend& be;
            const ContentId& ph;
            uint64_t size;
            InstallObserver* observer;
            bool& cancelled;
            uint64_t written = 0;
            bool write(uint64_t off, const void* d, size_t n) override {
                if (off != written || n > size - written || !be.writePlaceHolder(ph, off, d, n)) return false;
                written += n;
                if (observer) observer->onBytesProcessed(written, size);
                if (observer && observer->shouldCancel()) cancelled = true;
                if (cancelled) return false;
                return true;
            }
        } sink(backend_, ph, ncaSize, obs_, r.cancelled);
        if (obs_) obs_->onBytesProcessed(0, ncaSize);
        if (isNcz) {
            if (!crypto::nczReconstruct(nsp, e.offset, e.size, sink, r.nczTimings)) {
                r.error = "ncz reconstruct: " + e.name;
                return false;
            }
        } else {
            std::vector<uint8_t> buf(0x100000);
            while (sink.written < e.size) {
                const size_t want = (size_t)std::min<uint64_t>(buf.size(), e.size - sink.written);
                const size_t got = nsp.readSequential(buf.data(), e.offset + sink.written, want, e.offset + e.size);
                if (!got || got > want || !sink.write(sink.written, buf.data(), got)) {
                    r.error = "writePlaceHolder: " + e.name;
                    return false;
                }
            }
        }
        if (sink.written != ncaSize) { r.error = "incomplete NCA: " + e.name; return false; }
        if (!backend_.registerContent(cid, ph, required ? &required->digest : nullptr)) {
            r.error = "NCA verification or registration failed: " + e.name;
            return false;
        }
        ++r.ncasWritten;
        return true;
    };

    // --- Phase 1: register Meta NCAs and read all CNMTs ---
    std::vector<MetaToSet> metas;
    uint32_t requiredFirmware = 0;
    std::map<ContentId, ContentRequirement> requiredContent;
    for (const auto& e : package.entries()) {
        bool metaNca = endsWith(e.name, ".cnmt.nca");
        bool metaNcz = endsWith(e.name, ".cnmt.ncz");
        if (!metaNca && !metaNcz) continue;
        if (!writeNca(e, nullptr)) goto fail;
        note(Phase::ContentMeta, e.name.c_str());
        ContentId metaId{};
        if (!parseContentId(e.name, metaId)) { r.error = "bad meta NCA id"; goto fail; }
        std::vector<uint8_t> cnmt;
        // Horizon handles NCA decryption and authentication with its own key services.
        if (!backend_.readContentMeta(metaId, cnmt) || cnmt.empty()) {
            r.error = "system CNMT mount failed";
            goto fail;
        }
        uint64_t metaSize = metaNcz ? crypto::nczReconstructedSize(nsp, e.offset, e.size) : e.size;
        MetaToSet ms;
        if (!buildNcmMeta(cnmt.data(), cnmt.size(), metaId, metaSize, ms)) { r.error = "buildNcmMeta"; goto fail; }
        requiredFirmware = std::max(requiredFirmware, nxkit::systemVersion(ms.requiredSystemVersion));
        for (const auto& content : ms.contents) {
            const auto [it, inserted] = requiredContent.emplace(content.id, content);
            if (!inserted && (it->second.size != content.size || it->second.digest != content.digest)) {
                r.error = "conflicting CNMT records for the same NCA";
                goto fail;
            }
        }
        metas.push_back(std::move(ms));
    }
    if (metas.empty()) { r.error = "no Meta NCA in package"; goto fail; }

    if (requiredFirmware > firmware && (!obs_ || !obs_->confirmFirmware(requiredFirmware))) {
        r.cancelled = true;
        goto fail;
    }

    // --- Phase 2: install only non-Meta NCAs referenced by installed CNMT records ---
    uint64_t available = 0;
    if (backend_.freeSpace(available)) {
        for (const auto& [id, requirement] : requiredContent) {
            if (cancelled()) goto fail;
            bool exists = false;
            if (!backend_.hasContent(id, exists)) { r.error = "hasContent"; goto fail; }
            if (exists) continue;
            if (requirement.size > available) { r.error = "Not enough free space on the selected destination"; goto fail; }
            available -= requirement.size;
        }
    }
    if (obs_) {
        uint64_t total = 0;
        for (const auto& entry : requiredContent) {
            if (entry.second.size > UINT64_MAX - total) { total = 0; break; }
            total += entry.second.size;
        }
        obs_->onContentPlan(total, requiredContent.size());
    }
    for (const auto& e : package.entries()) {
        bool isNca = endsWith(e.name, ".nca") || endsWith(e.name, ".ncz");
        if (!isNca || endsWith(e.name, ".cnmt.nca") || endsWith(e.name, ".cnmt.ncz")) continue;
        ContentId id{};
        if (!parseContentId(e.name, id)) {
            note(Phase::WriteNca, e.name.c_str());
            r.error = "bad nca name: " + e.name;
            goto fail;
        }
        auto required = requiredContent.find(id);
        if (required == requiredContent.end()) { ++r.ncasSkipped; continue; }
        if (!writeNca(e, &required->second)) goto fail;
        if (obs_) obs_->onContentComplete(required->second.size);
        requiredContent.erase(required);
    }
    // A package can omit an NCA only when it is already present in storage.
    for (const auto& [id, required] : requiredContent) {
        note(Phase::VerifyNca, "locate referenced content in storage");
        if (cancelled()) goto fail;
        bool exists = false;
        if (!backend_.hasContent(id, exists)) { r.error = "hasContent"; goto fail; }
        if (!exists) { r.error = "CNMT references missing content"; goto fail; }
        if (!verifyExisting(id, required, "verify referenced content already in storage")) goto fail;
        if (obs_) obs_->onContentComplete(required.size);
    }

    // --- Phase 3: stage validated metadata without changing the database ---
    for (const auto& ms : metas) {
        note(Phase::ContentMeta, "stage installed content meta");
        if (!backend_.stageContentMeta(ms.id, ms.version, ms.type, ms.blob.data(), ms.blob.size())) {
            r.error = "stageContentMeta";
            goto fail;
        }
        ++r.metasStaged;
    }

    // --- Phase 4: es ticket import (.tik [+ .cert]) ---
    if (cancelled()) goto fail;
    for (const auto& e : package.entries()) {
        if (!endsWith(e.name, ".tik")) continue;
        note(Phase::ImportTicket, e.name.c_str());
        if (e.size == 0 || e.size > 1024 * 1024) { r.error = "invalid ticket size"; goto fail; }
        scratch.resize((size_t)e.size);
        if (nsp.read(scratch.data(), e.offset, scratch.size()) != scratch.size()) { r.error = "read tik"; goto fail; }
        std::vector<uint8_t> cert;
        const std::string certName = e.name.substr(0, e.name.size() - 4) + ".cert";
        for (const auto& candidate : package.entries()) {
            if (candidate.name != certName) continue;
            if (candidate.size == 0 || candidate.size > 1024 * 1024) { r.error = "invalid certificate size"; goto fail; }
            cert.resize((size_t)candidate.size);
            if (nsp.read(cert.data(), candidate.offset, cert.size()) != cert.size()) { r.error = "read cert"; goto fail; }
            break;
        }
        if (!backend_.importTicket(scratch.data(), scratch.size(),
                                   cert.empty() ? nullptr : cert.data(), cert.size())) {
            r.error = "es import"; goto fail;
        }
        ++r.ticketsImported;
    }
    // --- Phase 5: publish and commit the installed content metadata ---
    note(Phase::Commit, "commit");
    if (!backend_.commit()) { r.error = "commit"; goto fail; }

    r.recordPublished = backend_.applicationRecordPublished();
    backend_.closeStorage();
    r.ok = true;
    return r;
    } // end of package/loops scope
fail:
    r.failedPhase = phase;
    r.storageRestored = backend_.rollback();
    if (r.cancelled) r.error = "cancelled before ticket import";
    if (!r.storageRestored) r.error += "; storage cleanup incomplete";
    if (obs_) obs_->onError(phase, r.error.c_str());
    backend_.closeStorage();
    return r;
}

} // namespace dbi::install
