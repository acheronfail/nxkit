#include "rollback_transaction.h"
#include "catalog.h"
#include "control_cache.h"
#include <cstdio>
#include "firmware.h"
#include "open-dbi/install/meta_transaction.h"
#include "open-dbi/log/log.h"

#include <algorithm>
#include <array>
#include <set>
#include <vector>

namespace nxkit {
namespace {
bool ok(Result rc, const char* operation) {
    dbi::log::result("rollback", operation, rc);
    return R_SUCCEEDED(rc);
}

struct Storage {
    NcmContentMetaDatabase db{};
    NcmContentStorage files{};

    bool open(NcmStorageId id) {
        return ok(ncmOpenContentMetaDatabase(&db, id), "open database") &&
               ok(ncmOpenContentStorage(&files, id), "open content");
    }
    ~Storage() {
        if (serviceIsActive(&files.s)) ncmContentStorageClose(&files);
        if (serviceIsActive(&db.s)) ncmContentMetaDatabaseClose(&db);
    }

    // Check every retained base/fallback file on its own storage. For the
    // removed patch collect candidates only, including its Meta NCA.
    bool contents(const NcmContentMetaKey& key, std::vector<NcmContentId>* candidates = nullptr) {
        std::array<NcmContentInfo, 64> infos{};
        s32 index = 0;
        while (index <= UINT16_MAX) {
            s32 count = 0;
            if (!ok(ncmContentMetaDatabaseListContentInfo(&db, &count, infos.data(), infos.size(), &key, index),
                    "list content") || count < 0 || size_t(count) > infos.size()) return false;
            for (s32 i = 0; i < count; ++i) {
                const auto& info = infos[i];
                if (candidates) candidates->push_back(info.content_id);
                else {
                    s64 size = 0;
                    u64 expected = 0;
                    ncmContentInfoSizeToU64(&info, &expected);
                    if (!ok(ncmContentStorageGetSizeFromContentId(&files, &size, &info.content_id), "verify content") ||
                        size <= 0 || uint64_t(size) != expected) return false;
                }
            }
            index += count;
            if (size_t(count) < infos.size()) return index > 0;
        }
        return false;
    }
};

bool usable(const InstalledMeta& meta) {
    Storage storage;
    u32 required = 0;
    return storage.open(meta.storage) &&
           ok(ncmContentMetaDatabaseGetRequiredSystemVersion(&storage.db, &required, &meta.entry.key),
              "required firmware") && systemVersion(required) <= (hosversionGet() & 0xffffff) &&
           storage.contents(meta.entry.key);
}

// IApplicationManagerInterface commands 16/17 use a storage-qualified NCM key.
struct Record { NcmContentMetaKey key; u8 storage; u8 reserved[7]; };
static_assert(sizeof(Record) == 0x18);
using Records = std::vector<Record>;

bool matches(const Record& r, const InstalledMeta& m) {
    const auto& k = m.entry.key;
    return r.key.id == k.id && r.key.type == k.type && r.key.version == k.version &&
           r.key.install_type == k.install_type && r.storage == m.storage;
}

struct LaunchVersion {
    u64 app;
    Service manager{};
    u32 previous = 0;
    bool touched = false;

    explicit LaunchVersion(u64 id) : app(id) {}
    ~LaunchVersion() { if (serviceIsActive(&manager)) serviceClose(&manager); }

    bool open() {
        if (!ok(nsGetApplicationManagerInterface(&manager), "open manager") ||
            !ok(avmGetLaunchRequiredVersion(app, &previous), "read launch version")) return false;
        dbi::log::line("launch previous=v%u", previous);
        return true;
    }

    bool pushVersion(u32 version) {
        // Push even if the recorded requirement already matches. Upgrading the
        // requirement separately can reintroduce the floor we want to clear.
        touched = true;
        dbi::log::line("launch requested=v%u", version);
        const bool pushed = ok(avmPushLaunchVersion(app, version), "push launch version");
        invalidateControlCache(manager, app);
        u32 actual = 0;
        if (!ok(avmGetLaunchRequiredVersion(app, &actual), "verify launch version")) return false;
        dbi::log::line("launch resulting=v%u", actual);
        return pushed && actual == version;
    }

    std::string launchWarning() const {
        const auto rc = nsCheckApplicationLaunchVersion(app);
        if (ok(rc, "check launch version")) return {};
        char code[11];
        std::snprintf(code, sizeof code, "0x%08x", rc);
        return code;
    }
};

struct RollbackStore : LaunchVersion {
    const InstalledMeta& patch;
    const InstalledMeta& fallback;
    Storage storage;
    Records before, after;
    std::vector<u8> snapshot;
    std::vector<NcmContentId> candidates;
    bool recordRemoved = false;

    RollbackStore(u64 id, const InstalledMeta& remove, const InstalledMeta& keep)
        : LaunchVersion(id), patch(remove), fallback(keep) {}

    bool prepare(const InstalledMeta& base) {
        const auto& key = patch.entry.key;
        u64 size = 0, read = 0;
        if (!storage.open(patch.storage) ||
            !ok(ncmContentMetaDatabaseGetSize(&storage.db, &size, &key), "metadata size") ||
            !size || size > dbi::install::MetaTransaction::maxValueSize) return false;
        snapshot.resize(size);
        if (!ok(ncmContentMetaDatabaseGet(&storage.db, &key, &read, snapshot.data(), size), "read metadata") ||
            read != size || !storage.contents(key, &candidates) ||
            !open()) return false;

        // Preserve unrelated HOME records (including DLC). Older patches may
        // remain registered in NCM even when absent from the HOME record.
        if (!readRecord(before)) return false;
        for (const auto& r : before) {
            if (matches(r, patch)) continue;
            if (r.key.type == NcmContentMetaType_Patch &&
                (r.key.id != key.id || r.key.version >= key.version)) return false;
            after.push_back(r);
        }
        for (const auto* meta : {&base, &fallback}) {
            if (std::none_of(after.begin(), after.end(), [&](auto& r) { return matches(r, *meta); }))
                after.push_back({meta->entry.key, u8(meta->storage), {}});
        }
        return true;
    }

    bool readRecord(Records& records) {
        s32 count = 0;
        if (!ok(nsCountApplicationContentMeta(app, &count), "record count") || count < 1 || count > 32768) return false;
        records.resize(count + 1);
        const struct { u64 offset, id; } in{0, app};
        u32 written = 0;
        if (!ok(serviceDispatchInOut(&manager, 17, in, written,
                .buffer_attrs = { SfBufferAttr_Out | SfBufferAttr_HipcMapAlias },
                .buffers = { { records.data(), records.size() * sizeof(Record) } }), "list records") ||
            written != u32(count)) return false;
        records.resize(written);
        return true;
    }

    bool removePatch() {
        return ok(ncmContentMetaDatabaseRemove(&storage.db, &patch.entry.key), "remove patch") &&
               ok(ncmContentMetaDatabaseCommit(&storage.db), "commit");
    }
    bool restorePatch() {
        return ok(ncmContentMetaDatabaseSet(&storage.db, &patch.entry.key, snapshot.data(), snapshot.size()), "restore patch") &&
               ok(ncmContentMetaDatabaseCommit(&storage.db), "restore commit");
    }
    bool push(const Records& records) {
        const struct { u8 event; u8 padding[7]; u64 id; } in{3, {}, app};
        return ok(serviceDispatchIn(&manager, 16, in,
            .buffer_attrs = { SfBufferAttr_In | SfBufferAttr_HipcMapAlias },
            .buffers = { { records.data(), records.size() * sizeof(Record) } }), "publish record");
    }
    bool publish() {
        // DeleteApplicationRecord affects the HOME index only. Never call
        // DeleteApplicationEntity or DeleteApplicationCompletely here.
        recordRemoved = ok(serviceDispatchIn(&manager, 27, app), "remove HOME record");
        if (!recordRemoved || !push(after)) return false;
        Records current;
        if (!readRecord(current)) return false;
        bool basePresent = false, fallbackPresent = false;
        for (const auto& r : current) {
            if (r.key.type == NcmContentMetaType_Application && r.key.id == app) basePresent = true;
            if (r.key.type == NcmContentMetaType_Patch && r.key.version > fallback.entry.key.version)
                return false;
            if (matches(r, fallback)) fallbackPresent = true;
        }
        return basePresent && fallbackPresent;
    }
    bool restoreRecord() {
        if (!recordRemoved) return true;
        // Push may have failed with an empty index.
        serviceDispatchIn(&manager, 27, app);
        return push(before);
    }
    bool updateLaunchVersion() { return pushVersion(fallback.entry.key.version); }
    bool restoreLaunchVersion() {
        if (touched) return pushVersion(previous);
        if (recordRemoved) invalidateControlCache(manager, app);
        return true;
    }

    bool cleanup() {
        return cleanupUnused(candidates,
            [&](bool* orphan, const NcmContentId* ids, size_t count) {
                return ok(ncmContentMetaDatabaseLookupOrphanContent(&storage.db, orphan, ids, count),
                          "check references");
            },
            [&](const NcmContentId& id) {
                return ok(ncmContentStorageDelete(&storage.files, &id), "delete unused NCA");
            });
    }
};

RollbackResult run(u64 app, std::string_view expected, const ConfirmRemoval* removal) {
    bool running = true;
    if (!ok(nsIsAnyApplicationRunning(&running), "running application") || running)
        return {"failed", "Close any running game and open NXKit Companion from Album."};

    const RollbackResult stale{"failed", "Refresh the installed title list and check the versions again."};
    std::vector<InstalledMeta> records;
    if (!listInstalled(records)) return stale;
    const InstalledMeta *base = nullptr, *patch = nullptr, *keep = nullptr;
    std::set<u32> versions;
    for (const auto& m : records) {
        if (m.entry.application_id != app) continue;
        const auto& k = m.entry.key;
        if (k.install_type != NcmContentInstallType_Full) return stale;
        if (k.type == NcmContentMetaType_Application) {
            if (base || k.id != app) return stale;
            base = &m;
        } else if (k.type == NcmContentMetaType_Patch) {
            if (k.id != (app | 0x800) || !k.version || !versions.insert(k.version).second) return stale;
            if (!patch || k.version > patch->entry.key.version) {
                keep = patch;
                patch = &m;
            } else if (!keep || k.version > keep->entry.key.version) keep = &m;
        }
    }
    if (!base || (patch && patch->entry.key.version <= base->entry.key.version)) return stale;
    if (!removal) {
        const auto& current = patch ? *patch : *base;
        const auto version = current.entry.key.version;
        const auto plan = std::to_string(version) + " " + current.location + (patch ? " Update" : " Base");
        if (plan != expected) return stale;
        LaunchVersion launch(app);
        if (!launch.open() || !launch.pushVersion(version))
            return {"failed", "Could not verify the required version. No game files or saves were changed."};
        const auto warning = launch.launchWarning();
        auto message = "Required version reset to v" + std::to_string(version) + ".";
        if (!warning.empty())
            return {"partial", message + " The Switch may still require an update to launch (" + warning + ")."};
        return {"complete", message + " Game files and saves are unchanged."};
    }
    if (!patch) return stale;
    if (!keep) keep = base;
    const auto version = keep->entry.key.version;
    if (version >= patch->entry.key.version || version < base->entry.key.version) return stale;
    const auto plan = std::to_string(patch->entry.key.version) + " " + patch->location + " " +
                      std::to_string(version) + " " + keep->location + (keep == base ? " Base" : " Update");
    if (plan != expected) return stale;
    if (!usable(*base) || (keep != base && !usable(*keep)))
        return {"failed", "The base game or previous update is missing content or requires newer firmware. Nothing removed."};
    RollbackStore store(app, *patch, *keep);
    if (!store.prepare(*base)) return {"failed", "Could not verify the installed update and HOME records. Nothing removed."};
    return commitRollback(store, std::string("Reverted to ") + (keep == base ? "the base game" : "update") +
                          " v" + std::to_string(version) + ". Saves kept.", *removal);
}

RollbackResult withServices(u64 app, std::string_view expected, const ConfirmRemoval* removal) {
    dbi::log::reset();
    const RollbackResult unavailable{"failed", "Horizon title services unavailable. Nothing removed."};
    if ((app >> 48) != 0x0100 || (app & 0xfff) || !ok(nsInitialize(), "ns")) return unavailable;
    RollbackResult result = unavailable;
    if (ok(ncmInitialize(), "ncm")) {
        // AVM occasionally runs out of service sessions while HOME is active.
        Result rc = avmInitialize();
        for (int i = 1; i < 10 && rc == MAKERESULT(21, 3); ++i) {
            svcSleepThread(50'000'000);
            rc = avmInitialize();
        }
        if (ok(rc, "avm")) {
            result = run(app, expected, removal);
            avmExit();
        }
        ncmExit();
    }
    nsExit();
    return result;
}
}

RollbackResult rollbackUpdate(uint64_t app, std::string_view expected, const ConfirmRemoval& confirm) {
    return withServices(app, expected, &confirm);
}
RollbackResult resetRequiredVersion(uint64_t app, std::string_view expected) {
    return withServices(app, expected, nullptr);
}
}
