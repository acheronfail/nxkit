#include "ui.h"

#include <algorithm>
#include <cstdio>

namespace ui {

std::string byteSize(uint64_t bytes) {
    constexpr const char* units[] = {"B", "KiB", "MiB", "GiB", "TiB", "PiB", "EiB"};
    size_t unit = 0;
    double size = static_cast<double>(bytes);
    while (size >= 1024.0 && unit + 1 < std::size(units)) {
        size /= 1024.0;
        ++unit;
    }
    char value[32];
    std::snprintf(value, sizeof value, unit ? "%.1f %s" : "%.0f %s", size, units[unit]);
    return value;
}

std::string timeSpan(uint64_t seconds) {
    char value[32];
    const auto hours = static_cast<unsigned long long>(seconds / 3600);
    const auto minutes = static_cast<unsigned long long>(seconds / 60 % 60);
    const auto remainder = static_cast<unsigned long long>(seconds % 60);
    if (hours)
        std::snprintf(value, sizeof value, "%lluh %02llum %02llus", hours, minutes, remainder);
    else if (minutes)
        std::snprintf(value, sizeof value, "%llum %02llus", minutes, remainder);
    else
        std::snprintf(value, sizeof value, "%llus", remainder);
    return value;
}

Screen job(const char* heading, const Status& event, std::string_view message, Controls controls, Tone tone) {
    Screen screen(heading, std::string(message), controls, tone, event.diagnostic);
    auto& t = screen.transfer;
    const bool running = std::string_view(event.state) == "running";
    if (!running) {
        screen.title = tone == Tone::Success ? "Transfer complete"
                       : tone == Tone::Error ? "Transfer failed" : "Transfer result";
    }
    const bool folder = std::string_view(event.phase) == "copy-folder";
    const bool copying = folder || std::string_view(event.phase) == "copy-file";
    t.name = event.name.empty() ? heading : event.name;
    if (running) t.item = event.item;
    if (running && (event.total || event.contentTotal)) {
        t.progressLabel = event.total ? (folder ? "Folder" : "File") : "Content";
        t.fraction = std::min(1.0, event.total ? double(event.written) / event.total
                                               : double(event.contentDone) / event.contentTotal);
        if (event.rate && event.written < event.total)
            t.eta = timeSpan(1 + (event.total - event.written - 1) / event.rate) + " left";
    }
    auto& rows = t.stats;
    if (running && event.total)
        rows.emplace_back(folder ? "Folder" : "File", byteSize(event.written) + " / " + byteSize(event.total));
    if (event.contentTotal)
        rows.emplace_back("Content", byteSize(event.contentDone) + " / " + byteSize(event.contentTotal));
    if (running) {
        auto rate = [&](uint64_t bytes) {
            return bytes || (copying && event.elapsed) ? byteSize(bytes) + "/s" : "-";
        };
        rows.emplace_back("Transfer", rate(event.receiveRate));
        rows.emplace_back(copying ? "SD write" : "Processing", rate(event.rate));
    }
    rows.emplace_back("Elapsed", timeSpan(event.elapsed));
    rows.emplace_back("Free space",
                      event.capacity ? byteSize(event.freeSpace) + " / " + byteSize(event.capacity) : "-");
    rows.emplace_back("Destination", event.destination);
    if (event.filesTotal)
        rows.emplace_back("Files", std::to_string(event.filesDone) + " / " + std::to_string(event.filesTotal));
    rows.emplace_back("Received", byteSize(event.received));
    rows.emplace_back("Source size", event.sourceSize ? byteSize(event.sourceSize) : "-");
    return screen;
}

} // namespace ui
