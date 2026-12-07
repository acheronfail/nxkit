#pragma once

#include <string>

struct Catalog {
    std::string records;
    std::string warning;
};

Catalog readCatalog();
