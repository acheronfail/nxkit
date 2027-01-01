#pragma once

#include "discovery.h"
#include <functional>
#include <utility>

namespace ui {

constexpr char version[] = NXKIT_VERSION;
enum class Tone { Normal, Success, Warning, Error };
enum class Controls {
    None,
    PreviewAddress,
    Home,
    Computers,
    Payloads,
    Back,
    Disconnect,
    Cancel,
    Restore,
    Firmware,
    ConfirmDesktop,
    Locked
};
enum class Action { Wifi, USB, Address, Payloads, Exit, Select, Back, Approve, Next, Previous, Theme };

struct PayloadOption {
    std::string name, path;
};

struct Status {
    const char* state = "running";
    const char* phase = "prepare";
    uint64_t written = 0;
    uint64_t total = 0;
    std::string message;
    std::string diagnostic;
    std::string backupDigest;
    std::string fileDigest;
    std::string name;
    std::string item;
    const char* destination = "";
    uint64_t elapsed = 0;
    uint64_t rate = 0;
    uint64_t receiveRate = 0;
    uint64_t received = 0;
    uint64_t sourceSize = 0;
    uint64_t contentDone = 0;
    uint64_t contentTotal = 0;
    size_t filesDone = 0;
    size_t filesTotal = 0;
    uint64_t freeSpace = 0;
    uint64_t capacity = 0;
};

struct Battery {
    int percent = -1;
    bool charging = false;
};

struct Transfer {
    std::string name, item, progressLabel, eta;
    double fraction = -1;
    std::vector<std::pair<std::string, std::string>> stats;
};

struct Screen {
    std::string title, detail;
    Controls controls = Controls::None;
    Tone tone = Tone::Normal;
    std::string diagnostic;
    std::vector<nxkit::Computer> computers;
    std::vector<PayloadOption> payloads;
    Transfer transfer;

    Screen(std::string title, std::string detail, Controls controls, Tone tone = Tone::Normal,
           std::string diagnostic = {})
        : title(std::move(title)), detail(std::move(detail)), controls(controls), tone(tone),
          diagnostic(std::move(diagnostic)) {}
};

std::string byteSize(uint64_t bytes);
Screen job(const char* heading, const Status& event, std::string_view message, Controls controls,
           Tone tone = Tone::Normal);
Screen home(const std::string& notice = {}, Tone tone = Tone::Warning);
Screen picker(const std::vector<nxkit::Computer>& computers);
Screen payloadPicker(const std::vector<PayloadOption>& payloads);
using Handler = std::function<void(Action, size_t)>;
bool start(Handler handler);
void show(Screen screen);
void battery(Battery value);
bool frame();
void quit();
void setLight(bool light);

} // namespace ui
