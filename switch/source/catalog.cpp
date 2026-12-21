#include "catalog.h"
#include "open-dbi/log/log.h"

#include <switch.h>
#include <zlib.h>

#include <array>
#include <cstdio>
#include <cstring>
#include <map>
#include <memory>
#include <vector>

namespace {

struct Storage {
    const char* name;
    NcmStorageId id;
};

constexpr std::array<Storage, 2> locations{{
    {"Internal", NcmStorageId_BuiltInUser},
    {"SD card", NcmStorageId_SdCard},
}};
constexpr s32 maxRecords = 32768;

const char* typeName(u8 type) {
    switch (type) {
        case NcmContentMetaType_Application: return "Base";
        case NcmContentMetaType_Patch: return "Update";
        case NcmContentMetaType_AddOnContent: return "DLC";
        case NcmContentMetaType_DataPatch: return "DLC update";
        default: return nullptr;
    }
}

std::string clean(const char* input, size_t capacity) {
    std::string text;
    for (size_t i = 0; i < capacity && input[i] != 0; ++i) {
        auto c = static_cast<unsigned char>(input[i]);
        text += c < ' ' || c == 0x7f ? ' ' : static_cast<char>(c);
    }
    return text;
}

std::string displayName(NacpStruct& nacp) {
    // Format 1 replaces the 16 legacy entries with raw DEFLATE data for 32 entries.
    constexpr size_t formatOffset = 0x3215;
    auto* raw = reinterpret_cast<unsigned char*>(&nacp);
    std::vector<NacpLanguageEntry> expanded;
    if (hosversionAtLeast(21, 0, 0) && raw[formatOffset] != 0) {
        if (raw[formatOffset] != 1) return {};
        const size_t size = raw[0] | (static_cast<size_t>(raw[1]) << 8);
        if (size == 0 || size > 0x2ffe) return {};

        expanded.resize(32);
        z_stream stream{};
        stream.next_in = raw + 2;
        stream.avail_in = size;
        stream.next_out = reinterpret_cast<Bytef*>(expanded.data());
        stream.avail_out = expanded.size() * sizeof(NacpLanguageEntry);
        if (inflateInit2(&stream, -MAX_WBITS) != Z_OK) return {};
        const auto rc = inflate(&stream, Z_FINISH);
        inflateEnd(&stream);
        if (rc != Z_STREAM_END || stream.avail_in != 0 || stream.avail_out != 0) return {};

        static_assert(sizeof(NacpLanguageEntry) * 16 == 0x3000);
        std::memcpy(raw, expanded.data(), 0x3000);
        raw[formatOffset] = 0;
    }
    NacpLanguageEntry* entry = nullptr;
    if (R_SUCCEEDED(nacpGetLanguageEntry(&nacp, &entry)) && entry && entry->name[0])
        return clean(entry->name, sizeof entry->name);
    for (const auto& language : expanded) {
        if (language.name[0]) return clean(language.name, sizeof language.name);
    }
    return {};
}

std::string formatId(u64 id) {
    char text[17];
    std::snprintf(text, sizeof text, "%016llx", static_cast<unsigned long long>(id));
    return text;
}

void listStorage(Storage location, std::vector<InstalledMeta>& result, bool& incomplete) {
    NcmContentMetaDatabase database{};
    auto rc = ncmOpenContentMetaDatabase(&database, location.id);
    if (R_FAILED(rc)) {
        dbi::log::result("catalog", location.name, rc);
        incomplete = true;
        return;
    }
    std::vector<NcmApplicationContentMetaKey> records(256);
    s32 total = 0, written = 0;
    for (int attempt = 0; attempt < 3; ++attempt) {
        rc = ncmContentMetaDatabaseListApplication(&database, &total, &written, records.data(),
                                                 records.size(), NcmContentMetaType_Unknown);
        if (R_FAILED(rc) || total <= static_cast<s32>(records.size()) || total > maxRecords ||
            attempt == 2) break;
        records.resize(total);
    }
    ncmContentMetaDatabaseClose(&database);
    if (R_FAILED(rc) || written < 0 || written > static_cast<s32>(records.size()) || total < written) {
        dbi::log::result("catalog", "listApplication", rc);
        incomplete = true;
        return;
    }
    incomplete |= written < total;
    for (s32 i = 0; i < written; ++i) {
        result.push_back({records[i], location.id, location.name});
    }
}

}

bool listInstalled(std::vector<InstalledMeta>& result) {
    bool incomplete = false;
    for (const auto& storage : locations) listStorage(storage, result, incomplete);
    return !incomplete;
}

Catalog readCatalog() {
    Catalog result;
    dbi::log::reset();
    auto rc = ncmInitialize();
    if (R_FAILED(rc)) {
        dbi::log::result("catalog", "initialize", rc);
        result.warning = "Horizon could not open the title catalog. " + dbi::log::diagnostics();
        return result;
    }
    std::map<u64, std::string> byTitle;
    std::vector<InstalledMeta> records;
    bool incomplete = !listInstalled(records);
    ncmExit();
    for (const auto& record : records) {
        const auto& entry = record.entry;
        const auto* kind = typeName(entry.key.type);
        if (!kind || entry.key.install_type != NcmContentInstallType_Full || !entry.application_id)
            continue;
        auto& lines = byTitle[entry.application_id];
        lines += "content\t" + formatId(entry.key.id) + '\t' + std::to_string(entry.key.version) +
                 '\t' + kind + '\t' + record.location + '\n';
    }

    const bool controlAvailable = R_SUCCEEDED(nsInitialize());
    auto control = std::make_unique<NsApplicationControlData>();
    size_t count = 0;
    for (const auto& [id, lines] : byTitle) {
        std::string name, version;
        u64 size = 0;
        if (controlAvailable &&
            R_SUCCEEDED(nsGetApplicationControlData(NsApplicationControlSource_Storage, id, control.get(),
                                                     sizeof *control, &size)) && size >= sizeof(NacpStruct)) {
            auto& nacp = control->nacp;
            version = clean(nacp.display_version, sizeof nacp.display_version);
            name = displayName(nacp);
        }
        auto heading = "title\t" + formatId(id) + '\t' + name + '\t' + version + '\n';
        constexpr size_t maxCatalogSize = 8 * 1024 * 1024;
        if (count == maxRecords || heading.size() + lines.size() > maxCatalogSize - result.records.size()) {
            incomplete = true;
            break;
        }
        result.records += heading;
        result.records += lines;
        result.ids.push_back(id);
        ++count;
    }
    if (controlAvailable) nsExit();
    if (incomplete)
        result.warning = "Some storage could not be listed. " + dbi::log::diagnostics();
    else if (!controlAvailable)
        result.warning = "Horizon could not read title display names.";
    return result;
}

std::string readTitleIcon(uint64_t id) {
    if (R_FAILED(nsInitialize())) return {};
    auto control = std::make_unique<NsApplicationControlData>();
    u64 size = 0;
    const auto rc = nsGetApplicationControlData(NsApplicationControlSource_Storage, id, control.get(),
                                                sizeof *control, &size);
    nsExit();
    if (R_FAILED(rc) || size <= sizeof(NacpStruct) || size > sizeof *control) return {};
    return std::string(reinterpret_cast<const char*>(control->icon), size - sizeof(NacpStruct));
}
