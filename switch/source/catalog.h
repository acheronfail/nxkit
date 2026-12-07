#pragma once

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
