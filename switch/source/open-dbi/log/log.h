#pragma once

#include <cstdint>
#include <string>

namespace dbi::log {

void line(const char* format, ...) __attribute__((format(printf, 1, 2)));
void result(const char* phase, const char* operation, uint32_t rc);
void reset();
std::string diagnostics();

}
