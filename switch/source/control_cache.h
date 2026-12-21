#pragma once

#include <switch.h>
#include "open-dbi/log/log.h"

namespace nxkit {
// IApplicationManagerInterface::InvalidateApplicationControlCache. A stale
// icon or display version is recoverable and must not undo a committed change.
inline void invalidateControlCache(Service& manager, u64 app) {
    dbi::log::result("ns", "invalidate control cache", serviceDispatchIn(&manager, 404, app));
}
}
