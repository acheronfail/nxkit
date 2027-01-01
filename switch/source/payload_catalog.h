#pragma once

#include <string>
#include <vector>

namespace nxkit {

struct PayloadFile {
    std::string name;
    std::string path;
};

// sdRoot is "sdmc:" on the console; an ordinary directory can be used in tests.
std::vector<PayloadFile> listPayloadFiles(const std::string& sdRoot);

} // namespace nxkit
