#include "ui.h"
#include <algorithm>
#include <array>
#include <chrono>
#include <cstdio>
#include <optional>
#include <glad/glad.h>
#include <SDL.h>

namespace {
using namespace ui;
using Clock = std::chrono::steady_clock;
constexpr std::array<std::string_view, 16> scenes{
    "home",  "search",      "computers", "usb",     "connected", "install", "complete", "warning",
    "empty", "interrupted", "long",      "address", "copy",      "saves",   "failed",   "restore"};

Screen sample(std::string_view name) {
    if (name == "computers" || name == "long") {
        std::vector<nxkit::Computer> list{
            {"Studio", "192.168.1.14"}, {"Living Room", "192.168.1.32"}, {"Laptop", "192.168.1.55"}};
        if (name == "long")
            for (int i = 3; i < 12; ++i)
                list.push_back({"Editing workstation in the upstairs studio " + std::to_string(i),
                                "192.168.100." + std::to_string(100 + i)});
        return picker(list);
    }
    if (name == "search")
        return {"Finding computers", "Start Wi-Fi pairing in NXKit on your computer.", Controls::Back};
    if (name == "usb")
        return {"USB connection", "Connect a USB data cable and select Connect USB in NXKit.", Controls::Back,
                Tone::Normal, "Detached"};
    if (name == "address")
        return {"Enter address", "The Switch opens its system keyboard here. Use A to simulate pairing.",
                Controls::PreviewAddress};
    if (name == "connected")
        return {"Connected", "Choose a tool in NXKit on your computer.", Controls::Disconnect, Tone::Success};
    if (name == "saves") return {"Exporting saves", "3 / 8 saves   |   24.0 MiB", Controls::Cancel};
    if (name == "restore")
        return {"Game may need an update",
                "Choose in NXKit on your computer. Restoring in 2 minutes if unanswered.", Controls::Restore,
                Tone::Warning};
    if (name == "install" || name == "complete" || name == "failed" || name == "copy") {
        constexpr uint64_t mib = 1 << 20;
        Status e;
        e.name = "Orbit Circuit.nsp";
        e.phase = "write-nca";
        e.item = "Program";
        e.destination = "SD card";
        e.written = e.received = 384 * mib;
        e.total = e.sourceSize = 640 * mib;
        e.contentDone = 480 * mib;
        e.contentTotal = 800 * mib;
        e.rate = e.receiveRate = 24 * mib;
        e.elapsed = 16;
        e.freeSpace = 68000 * mib;
        e.capacity = 122880 * mib;
        e.filesDone = 3;
        e.filesTotal = 8;
        if (name == "copy") {
            e.name = "Screenshots";
            e.item.clear();
            e.contentTotal = 0;
            e.filesTotal = 0;
            e.phase = "copy-folder";
            return job("Receiving folder", e, "Writing folder to the SD card", Controls::Cancel);
        }
        if (name == "failed") {
            e.state = "failed";
            e.diagnostic = "Connection closed during transfer. Check the connection and try again.";
            return job("Connected", e, "Lost the connection to NXKit", Controls::Disconnect, Tone::Error);
        }
        if (name == "complete") {
            e.state = "complete";
            e.received = e.total;
            e.contentDone = e.contentTotal;
            e.filesDone = e.filesTotal;
            e.elapsed = 27;
            return job("Connected", e, "Title installed", Controls::Disconnect, Tone::Success);
        }
        return job("Installing package", e, "Writing content", Controls::Cancel);
    }
    if (name == "warning")
        return {"Firmware warning", "Requires Horizon 20.0.0. Switch runs 19.0.1. Game may not launch.",
                Controls::ConfirmDesktop, Tone::Warning};
    if (name == "empty") return home("No computers found. Start pairing in NXKit or press X to enter an address.");
    if (name == "interrupted")
        return {"Connection interrupted", "Waiting for NXKit to respond.", Controls::Disconnect, Tone::Warning};
    return home();
}

bool capture(const char* path) {
    int w, h;
    SDL_GL_GetDrawableSize(SDL_GL_GetCurrentWindow(), &w, &h);
    std::vector<unsigned char> pixels(w * h * 4);
    glReadPixels(0, 0, w, h, GL_RGBA, GL_UNSIGNED_BYTE, pixels.data());
    auto* file = std::fopen(path, "wb");
    if (!file) return false;
    std::fprintf(file, "P6\n%d %d\n255\n", w, h);
    std::vector<unsigned char> row(w * 3);
    for (int y = h - 1; y >= 0; --y) {
        for (int x = 0; x < w; ++x)
            std::copy_n(&pixels[(y * w + x) * 4], 3, &row[x * 3]);
        std::fwrite(row.data(), 1, row.size(), file);
    }
    return std::fclose(file) == 0;
}
} // namespace

int main(int argc, char** argv) {
    using namespace ui;
    bool light = false;
    const char* output = nullptr;
    std::string_view scene = "home";
    for (int i = 1; i < argc; i++) {
        std::string_view arg = argv[i];
        if (arg == "--light")
            light = true;
        else if (arg == "--capture" && i + 1 < argc)
            output = argv[++i];
        else if (std::find(scenes.begin(), scenes.end(), arg) != scenes.end())
            scene = arg;
        else {
            std::puts("companion-preview [--light] [--capture file.ppm] [scene]");
            for (auto s : scenes)
                std::printf(" %s", s.data());
            std::puts("");
            return arg == "--help" ? 0 : 1;
        }
    }
    std::puts("NXKit Companion preview   N/P scenes   T theme   Enter select   Esc back   Y USB   X address");
    std::optional<Action> event;
    if (!start([&](Action a, size_t) { event = a; })) return 1;
    setLight(light);
    auto since = Clock::now();
    auto display = [&](std::string_view next) {
        since = Clock::now();
        scene = next;
        show(sample(scene));
        battery({scene == "empty" ? 18 : scene == "interrupted" ? 7 : 83, scene == "usb"});
    };
    display(scene);
    bool success = true;
    while (frame()) {
        auto elapsed = Clock::now() - since;
        if (output && elapsed > std::chrono::milliseconds(650)) {
            success = capture(output);
            quit();
        } else if (event) {
            auto index = std::find(scenes.begin(), scenes.end(), scene) - scenes.begin();
            switch (*event) {
            case Action::Next:
                display(scenes[(index + 1) % scenes.size()]);
                break;
            case Action::Previous:
                display(scenes[(index + scenes.size() - 1) % scenes.size()]);
                break;
            case Action::Theme:
                setLight(light = !light);
                break;
            case Action::Wifi:
                display("search");
                break;
            case Action::USB:
                display("usb");
                break;
            case Action::Address:
                display("address");
                break;
            case Action::Exit:
                quit();
                break;
            case Action::Back:
                display(scene == "install" || scene == "copy" || scene == "saves" || scene == "warning" ||
                                scene == "restore"
                            ? "connected"
                            : "home");
                break;
            default:
                display("connected");
                break;
            }
            event.reset();
        } else if (!output && elapsed > std::chrono::seconds(2)) {
            if (scene == "search") display("computers");
            if (scene == "usb") display("connected");
        }
    }
    return success ? 0 : 1;
}
