#pragma once

#include "rollback.h"
#include <algorithm>
#include <array>
#include <vector>

namespace nxkit {

// Only consider files from this exact patch. Shared files and batches whose
// references could not be checked stay on disk.
template<class Id, class Lookup, class Remove>
bool cleanupUnused(const std::vector<Id>& candidates, Lookup lookup, Remove remove) {
    bool complete = true;
    for (size_t i = 0; i < candidates.size();) {
        std::array<bool, 64> orphan{};
        const auto count = std::min(orphan.size(), candidates.size() - i);
        if (!lookup(orphan.data(), candidates.data() + i, count)) return false;
        for (size_t j = 0; j < count; ++j) {
            if (orphan[j] && !remove(candidates[i+j])) complete = false;
        }
        i += count;
    }
    return complete;
}

// Only a failed final launch check can be overridden. Keep the original
// content available until the decision so restoration never needs a package.
// NCM changes are visible in memory even when a commit reports an error.
template<class Store>
RollbackResult commitRollback(Store& store, std::string destination, const ConfirmRemoval& confirm) {
    if (!store.removePatch()) {
        if (!store.restorePatch())
            return {"partial", "Could not restore update metadata. Files retained. Refresh before retrying."};
        return {"failed", "Could not remove update metadata. The update was restored."};
    }
    const bool published = store.publish();
    const bool updated = published && store.updateLaunchVersion();
    const auto warning = updated ? store.launchWarning() : std::string{};
    if (!updated || (!warning.empty() && (!confirm || !confirm(warning)))) {
        bool restored = store.restorePatch();
        if (!store.restoreRecord()) restored = false;
        if (!store.restoreLaunchVersion()) restored = false;
        if (!restored)
            return {"partial", "Could not fully restore Horizon records. Files retained. Refresh and check the installation."};
        if (!warning.empty())
            return {"canceled", "The update was restored. The older version failed the launch check (" + warning + ")."};
        return {"failed", published ? "Could not reset the required version. The update was restored."
                                    : "Could not update the HOME Menu. The update was restored."};
    }
    if (!warning.empty())
        destination += " The game may still require an update to launch (" + warning + ").";
    if (!store.cleanup())
        return {"partial", destination + " Some unused update files could not be removed."};
    return {"complete", destination};
}
}
