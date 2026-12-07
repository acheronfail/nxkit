#pragma once

#include <cstdint>
#include <string>
#include <string_view>
#include <vector>

namespace nxkit {

struct Computer {
    std::string name;
    std::string address;
    uint16_t port = 0;
};

std::vector<Computer> findComputers();
std::string resolveLocalName(std::string host);
bool validHostname(std::string_view host);

}
