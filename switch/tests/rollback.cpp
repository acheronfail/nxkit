// Host-side fault injection, no console or devkitPro required.
#include "firmware.h"
#include "open-dbi/install/meta_builder.h"
#include "rollback_transaction.h"

#include <cassert>
#include <string>

struct Store {
    std::string calls;
    std::string failures;
    bool call(char op) {
        calls += op;
        return failures.find(op) == std::string::npos;
    }
    bool removePatch() { return call('M'); }
    bool publish() { return call('P'); }
    bool updateLaunchVersion() { return call('V'); }
    std::string launchWarning() { return call('L') ? "" : "0x00015810"; }
    bool restorePatch() { return call('m'); }
    bool restoreRecord() { return call('p'); }
    bool restoreLaunchVersion() { return call('v'); }
    bool cleanup() { return call('C'); }
};

void check(const char* failures, const char* operations, const char* state, bool proceed = false) {
    Store store{{}, failures};
    auto result = nxkit::commitRollback(store, "Reverted.", [&](const std::string& code) {
        assert(code == "0x00015810");
        store.calls += '?';
        return proceed;
    });
    if (proceed) assert(result.message.find("0x00015810") != std::string::npos);
    assert(store.calls == operations);
    assert(result.state == std::string(state));
}

int main() {
    check("", "MPVLC", "complete");
    check("M", "Mm", "failed");
    check("Mm", "Mm", "partial");
    check("P", "MPmpv", "failed");
    check("V", "MPVmpv", "failed");
    check("Vm", "MPVmpv", "partial");
    check("Pp", "MPmpv", "partial");
    check("Vv", "MPVmpv", "partial");
    check("L", "MPVL?mpv", "canceled");
    check("Lv", "MPVL?mpv", "partial");
    check("L", "MPVL?C", "complete", true);
    check("LC", "MPVL?C", "partial", true);
    Store disconnected{{}, "L"};
    nxkit::commitRollback(disconnected, "Reverted.", {});
    assert(disconnected.calls == "MPVLmpv");
    check("C", "MPVLC", "partial");

    std::vector<int> candidates(65, 1);
    candidates[0] = 2; // unique
    candidates[64] = 3; // second batch
    std::vector<int> deleted;
    auto remove = [&](int id) { deleted.push_back(id); return true; };
    auto lookup = [](bool* orphan, const int* ids, size_t count) {
        for (size_t i = 0; i < count; ++i) orphan[i] = ids[i] != 1;
        return true;
    };
    assert(nxkit::cleanupUnused(candidates, lookup, remove));
    assert((deleted == std::vector<int>{2, 3}));
    deleted.clear();
    assert(!nxkit::cleanupUnused(candidates, [](bool*, const int*, size_t) { return false; }, remove));
    assert(deleted.empty());

    using namespace dbi::install;
    uint8_t cnmt[0x38]{};
    cnmt[0x0e] = 0x18;
    cnmt[0x2a] = 0x60;
    cnmt[0x2b] = 0x5c;
    MetaToSet out;
    for (auto type : {0x80, 0x81, 0x82}) {
        cnmt[0x0c] = type;
        assert(buildNcmMeta(cnmt, sizeof cnmt, {}, 42, out));
        auto version = nxkit::systemVersion(out.requiredSystemVersion);
        if (type == 0x82) assert(!version);
        else {
            assert(nxkit::versionText(version) == "23.6.0");
            assert(version > 0x170500);
        }
    }
}
