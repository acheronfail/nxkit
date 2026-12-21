#pragma once

#include <switch.h>
#include <cstdint>
#include <string>
#include <vector>

struct Catalog {
    std::string records;
    std::string warning;
    std::vector<uint64_t> ids;
};

Catalog readCatalog();
std::string readTitleIcon(uint64_t id);

struct InstalledMeta {
    NcmApplicationContentMetaKey entry;
    NcmStorageId storage;
    const char* location;
};

// Caller owns ncmInitialize. False means at least one storage was incomplete.
bool listInstalled(std::vector<InstalledMeta>& result);
