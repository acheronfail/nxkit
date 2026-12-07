#include "open-dbi/log/log.h"

#include <cstdarg>
#include <cstdio>

namespace dbi::log {
namespace {
std::string summary;

void add(const char* message) {
    if (!summary.empty()) summary += " | ";
    summary += message;
    if (summary.size() > 880) summary.erase(0, summary.size() - 880);
}
}

void reset() { summary.clear(); }

std::string diagnostics() { return summary; }

void line(const char* format, ...) {
    char buffer[256];
    va_list args;
    va_start(args, format);
    std::vsnprintf(buffer, sizeof buffer, format, args);
    va_end(args);
    add(buffer);
}

void result(const char* phase, const char* operation, uint32_t rc) {
    if (rc != 0) line("%s/%s 0x%08x", phase, operation, rc);
}

}
