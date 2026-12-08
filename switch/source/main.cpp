#include "catalog.h"
#include "discovery.h"
#include "sd_copy.h"
#include "storage_info.h"
#include "usb_client.h"
#include "open-dbi/http/http_client.h"
#include "open-dbi/install/ncm_backend.h"
#include "open-dbi/log/log.h"

#include <switch.h>

#include <algorithm>
#include <cerrno>
#include <charconv>
#include <chrono>
#include <cstdio>
#include <optional>
#include <string>
#include <string_view>
#include <utility>
#include <sys/stat.h>

namespace {

using dbi::http::CurlHttpClient;
using nxkit::SessionClient;
using dbi::http::HttpFileSource;
using dbi::http::HttpResponse;
using dbi::install::Phase;
using dbi::install::StorageId;
using Clock = std::chrono::steady_clock;

constexpr const char* form = "Content-Type: application/x-www-form-urlencoded";
constexpr const char* text = "Content-Type: text/plain; charset=utf-8";
constexpr const char* jpeg = "Content-Type: image/jpeg";
constexpr const char* companionVersion = "1.9";
constexpr size_t addressInputLimit = 272;
constexpr char lastAddressPath[] = "sdmc:/switch/nxkit/last-address.txt";
constexpr char lastAddressBackup[] = "sdmc:/switch/nxkit/last-address.txt.bak";

std::string encode(std::string_view value) {
    constexpr char hex[] = "0123456789ABCDEF";
    std::string output;
    for (unsigned char c : value) {
        if ((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
            (c >= '0' && c <= '9') || c == '_' || c == '-' || c == '.' || c == '~') {
            output += static_cast<char>(c);
        } else {
            output += '%';
            output += hex[c >> 4];
            output += hex[c & 15];
        }
    }
    return output;
}

bool parseNumber(std::string_view value, uint64_t& number) {
    if (value.empty()) return false;
    const auto [end, error] = std::from_chars(value.data(), value.data() + value.size(), number);
    return error == std::errc{} && end == value.data() + value.size();
}

bool idNumber(std::string_view value, uint64_t& number) {
    return parseNumber(value, number) && number != 0;
}

bool isHex(std::string_view value, size_t length) {
    return value.size() == length && value.find_first_not_of("0123456789abcdef") == std::string_view::npos;
}

bool parseCatalogTitle(std::string_view value, uint64_t& revision, uint64_t& id) {
    const auto space = value.find(' ');
    if (space == std::string_view::npos || !idNumber(value.substr(0, space), revision)) return false;
    const auto title = value.substr(space + 1);
    if (title.size() != 16) return false;
    const auto [end, error] = std::from_chars(title.data(), title.data() + title.size(), id, 16);
    return error == std::errc{} && end == title.data() + title.size() && id != 0;
}

void lowercase(std::string& value) {
    for (auto& c : value) {
        if (c >= 'A' && c <= 'Z') c += 'a' - 'A';
    }
}

bool validPIN(std::string_view pin) {
    return pin.size() == 4 && pin.find_first_not_of("0123456789") == std::string_view::npos;
}

struct WiFiTarget {
    std::string origin;
    std::string name;
    std::string pin;
    std::string address;
};

bool parseWiFiAddress(std::string_view value, std::string_view& host, uint64_t& port) {
    const auto colon = value.find(':');
    if (colon == std::string_view::npos) return false;
    host = value.substr(0, colon);
    return nxkit::validHostname(host) && idNumber(value.substr(colon + 1), port) && port <= 65535;
}

WiFiTarget manualTarget(std::string_view value) {
    const auto slash = value.find('/');
    const auto pin = slash == std::string_view::npos ? std::string_view{} : value.substr(slash + 1);
    if (slash != std::string_view::npos && !validPIN(pin)) return {};
    std::string_view hostname;
    uint64_t port = 0;
    if (!parseWiFiAddress(value.substr(0, slash), hostname, port)) return {};

    std::string host(hostname);
    lowercase(host);
    auto address = host;
    if (host.size() > 6 && (host.compare(host.size() - 6, 6, ".local") == 0 ||
                           (host.size() > 7 && host.compare(host.size() - 7, 7, ".local.") == 0))) {
        auto resolved = nxkit::resolveLocalName(host);
        if (!resolved.empty()) address = std::move(resolved);
    }
    const auto portSuffix = ':' + std::to_string(port);
    return {"http://" + address + portSuffix, host, std::string(pin), host + portSuffix};
}

bool enterText(const char* header, const char* guide, size_t limit, std::string& value, bool pin = false) {
    SwkbdConfig keyboard;
    if (R_FAILED(swkbdCreate(&keyboard, 0))) return false;
    swkbdConfigMakePresetDefault(&keyboard);
    swkbdConfigSetHeaderText(&keyboard, header);
    swkbdConfigSetGuideText(&keyboard, guide);
    swkbdConfigSetStringLenMax(&keyboard, limit);
    if (pin) {
        swkbdConfigSetType(&keyboard, SwkbdType_NumPad);
        swkbdConfigSetStringLenMin(&keyboard, limit);
    }
    if (!value.empty()) swkbdConfigSetInitialText(&keyboard, value.c_str());
    char input[300]{};
    const Result rc = swkbdShow(&keyboard, input, sizeof input);
    swkbdClose(&keyboard);
    if (R_FAILED(rc)) return false;
    value = input;
    return true;
}

enum class Tone { Normal, Success, Warning, Error };

constexpr const char* reset = "\x1b[0m";
constexpr const char* controlColor = "\x1b[48;2;15;35;49m\x1b[38;2;99;221;241m";
constexpr const char* titleColor = "\x1b[38;2;255;126;142m";
constexpr const char* logColor = "\x1b[38;2;153;167;184m";
constexpr const char* selectionColor = "\x1b[38;2;99;221;241m";

const char* statusColor(Tone tone) {
    switch (tone) {
        case Tone::Success: return "\x1b[38;2;124;225;167m";
        case Tone::Warning: return "\x1b[38;2;255;207;116m";
        case Tone::Error: return "\x1b[38;2;255;120;138m";
        default: return "\x1b[38;2;235;242;250m";
    }
}

std::string consoleText(std::string_view value) {
    std::string safe(value);
    for (auto& c : safe) {
        if (static_cast<unsigned char>(c) < ' ' || c == 0x7f) c = ' ';
    }
    return safe;
}

PrintConsole* appConsole = nullptr;
bool batteryServiceReady = false;
Clock::time_point nextBatteryRead = Clock::time_point::min();
std::string batteryText = "Battery --%?";

bool sampleBattery() {
    const auto now = Clock::now();
    if (!batteryServiceReady || now < nextBatteryRead) return false;
    nextBatteryRead = now + std::chrono::seconds(1);

    std::string label = "Battery ";
    u32 percentage = 0;
    if (R_SUCCEEDED(psmGetBatteryChargePercentage(&percentage))) {
        label += std::to_string(std::min(percentage, 100u)) + "%";
    } else {
        label += "--%";
    }

    PsmChargerType charger{};
    if (R_FAILED(psmGetChargerType(&charger))) {
        label += '?';
    } else if (charger == PsmChargerType_EnoughPower || charger == PsmChargerType_LowPower) {
        bool chargingEnabled = false;
        if (R_FAILED(psmIsBatteryChargingEnabled(&chargingEnabled))) label += '?';
        else if (chargingEnabled) label += '+';
    }

    if (label == batteryText) return false;
    batteryText = std::move(label);
    return true;
}

void printBatteryStatus() {
    constexpr int fieldWidth = sizeof("Battery 100%+") - 1;
    const int column = appConsole->windowWidth - fieldWidth + 1;
    printf("\x1b[1;%dH%s%*s%s", column, logColor, fieldWidth, batteryText.c_str(), reset);
}

void refreshBattery() {
    if (!sampleBattery()) return;
    // Preserve the cursor while repainting the battery field.
    printf("\x1b[s");
    printBatteryStatus();
    printf("\x1b[u");
    consoleUpdate(nullptr);
}

void screenHeader(const char* title, const char* controls) {
    sampleBattery();
    consoleClear();
    printf("%sNXKit Companion%s %s%s", titleColor, logColor, companionVersion, reset);
    printBatteryStatus();
    printf("\n\n");
    if (*controls) printf("%s %s %s\n\n", controlColor, controls, reset);
    printf("%s%s%s\n", titleColor, title, reset);
}

void draw(const char* title, std::string_view detail, const char* controls, Tone tone = Tone::Normal,
          std::string_view diagnostic = {}) {
    screenHeader(title, controls);
    if (!detail.empty()) printf("\n%s%s%s\n", statusColor(tone), consoleText(detail).c_str(), reset);
    if (!diagnostic.empty()) {
        const auto log = consoleText(diagnostic.substr(0, 520));
        printf("\n%sDiagnostics\n%s%s\n", logColor, log.c_str(), reset);
    }
    consoleUpdate(nullptr);
}

bool chooseComputer(const std::vector<nxkit::Computer>& computers, PadState& pad, size_t& selection) {
    if (computers.size() == 1) return true;
    bool redraw = true;
    while (appletMainLoop()) {
        if (redraw) {
            screenHeader("Choose a computer", "Up / Down  Select     A  Continue     B  Back");
            printf("\n");
            for (size_t i = 0; i < computers.size(); ++i) {
                const auto& entry = computers[i];
                printf("%s%c %.32s  %s%s\n", i == selection ? selectionColor : reset,
                       i == selection ? '>' : ' ', entry.name.c_str(), entry.address.c_str(), reset);
            }
            consoleUpdate(nullptr);
            redraw = false;
        } else {
            refreshBattery();
        }
        svcSleepThread(16000000);
        padUpdate(&pad);
        const auto buttons = padGetButtonsDown(&pad);
        if (buttons & HidNpadButton_B) break;
        if (buttons & HidNpadButton_A) return true;
        if (buttons & HidNpadButton_AnyUp) {
            selection = selection == 0 ? computers.size() - 1 : selection - 1;
            redraw = true;
        } else if (buttons & HidNpadButton_AnyDown) {
            selection = (selection + 1) % computers.size();
            redraw = true;
        }
    }
    return false;
}

std::string deviceInfo() {
    const auto version = hosversionGet();
    char firmware[40];
    std::snprintf(firmware, sizeof firmware, "%u.%u.%u", (version >> 16) & 255,
                  (version >> 8) & 255, version & 255);
    return std::string("protocol=1&version=") + companionVersion + "&firmware=" + firmware +
        "&mode=" + (appletGetAppletType() == AppletType_Application ? "application" : "applet") +
        "&filecopy=1&storage=1&artwork=1&deletion=1";
}

struct Status {
    const char* state = "running";
    const char* phase = "prepare";
    uint64_t written = 0;
    uint64_t total = 0;
    std::string message;
    std::string diagnostic;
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

bool sendStatus(SessionClient& http, const std::string& url, const Status& event, std::string& response) {
    auto body = std::string("state=") + event.state + "&phase=" + event.phase +
        "&written=" + std::to_string(event.written) + "&total=" + std::to_string(event.total) +
        "&message=" + encode(std::string_view(event.message).substr(0, 352)) +
        "&diagnostic=" + encode(std::string_view(event.diagnostic).substr(0, 720));
    if (*event.destination) {
        body += "&item=" + encode(std::string_view(event.item).substr(0, 80)) +
            "&elapsed=" + std::to_string(event.elapsed) + "&rate=" + std::to_string(event.rate) +
            "&receive_rate=" + std::to_string(event.receiveRate) + "&received=" + std::to_string(event.received) +
            "&content_done=" + std::to_string(event.contentDone) + "&content_total=" + std::to_string(event.contentTotal) +
            "&files_done=" + std::to_string(event.filesDone) + "&files_total=" + std::to_string(event.filesTotal) +
            "&free=" + std::to_string(event.freeSpace) + "&capacity=" + std::to_string(event.capacity);
    }
    long code = 0;
    return http.post(url, body, form, nullptr, response, code) && code == 200;
}

const char* phaseLabel(std::string_view phase) {
    if (phase == "parse") return "Reading package metadata";
    if (phase == "write-nca") return "Writing content";
    if (phase == "verify-nca") return "Checking installed content";
    if (phase == "content-meta") return "Processing title metadata";
    if (phase == "import-ticket") return "Importing ticket";
    if (phase == "commit") return "Registering title";
    if (phase == "copy-file") return "Writing file to the SD card";
    if (phase == "save-file") return "Saving file";
    if (phase == "update-companion") return "Replacing the companion NRO";
    return "Preparing package";
}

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
    if (hours) std::snprintf(value, sizeof value, "%lluh %02llum %02llus", hours, minutes, remainder);
    else if (minutes) std::snprintf(value, sizeof value, "%llum %02llus", minutes, remainder);
    else std::snprintf(value, sizeof value, "%llus", remainder);
    return value;
}

void drawProgressBar(const char* label, uint64_t done, uint64_t total) {
    const double fraction = std::min(1.0, double(done) / total);
    constexpr int width = 26;
    const int filled = int(fraction * width);
    printf("\n%s  %s[%s%s]%s  %.0f%%\n", label, selectionColor, std::string(filled, '=').c_str(),
           std::string(width - filled, '-').c_str(), reset, fraction * 100);
}

void drawJob(const char* heading, const Status& event, std::string_view message,
             const char* controls, Tone tone = Tone::Normal) {
    screenHeader(heading, controls);
    if (!event.name.empty()) {
        printf("%s%s%s\n", selectionColor, consoleText(std::string_view(event.name).substr(0, 66)).c_str(), reset);
    }
    printf("\n%s%s%s\n", statusColor(tone), consoleText(message).c_str(), reset);
    const bool running = std::string_view(event.state) == "running";
    if (running && !event.item.empty()) {
        printf("%s%s%s\n", logColor, consoleText(std::string_view(event.item).substr(0, 66)).c_str(), reset);
    }
    if (running && event.total > 0) {
        drawProgressBar("File", event.written, event.total);
        printf("%s / %s", byteSize(event.written).c_str(), byteSize(event.total).c_str());
        if (event.rate && event.written < event.total) {
            const auto remaining = event.total - event.written;
            printf("  |  %s/s  |  %s left", byteSize(event.rate).c_str(),
                timeSpan(1 + (remaining - 1) / event.rate).c_str());
        }
        printf("\n");
    }
    if (event.contentTotal > 0) {
        drawProgressBar("Content", event.contentDone, event.contentTotal);
        printf("%s / %s  |  %zu / %zu files\n", byteSize(event.contentDone).c_str(),
               byteSize(event.contentTotal).c_str(), event.filesDone, event.filesTotal);
    }
    printf("\nElapsed  %s", timeSpan(event.elapsed).c_str());
    if (event.sourceSize > 0) printf("  |  Source file  %s", byteSize(event.sourceSize).c_str());
    printf("\nReceived  %s", byteSize(event.received).c_str());
    if (running && event.receiveRate) printf("  |  %s/s", byteSize(event.receiveRate).c_str());
    printf("\n%s", event.destination);
    if (event.capacity) printf("  |  %s free of %s", byteSize(event.freeSpace).c_str(), byteSize(event.capacity).c_str());
    else printf("  |  Free space unavailable");
    printf("\n");
    if (!event.diagnostic.empty()) {
        printf("\n%s%s%s\n", logColor, consoleText(std::string_view(event.diagnostic).substr(0, 520)).c_str(), reset);
    }
    consoleUpdate(nullptr);
}

class AutoSleepGuard {
public:
    AutoSleepGuard() {
        bool disabled = false;
        if (R_SUCCEEDED(appletIsAutoSleepDisabled(&disabled)) && !disabled) {
            restore_ = R_SUCCEEDED(appletSetAutoSleepDisabled(true));
        }
    }

    ~AutoSleepGuard() {
        if (restore_) appletSetAutoSleepDisabled(false);
    }

    AutoSleepGuard(const AutoSleepGuard&) = delete;
    AutoSleepGuard& operator=(const AutoSleepGuard&) = delete;

private:
    bool restore_ = false;
};

class InstallObserver : public dbi::install::InstallObserver {
public:
    InstallObserver(SessionClient& http, HttpFileSource& source, const std::string& url, PadState& pad,
                    StorageId target, std::string_view name, const char* heading, bool copying = false)
        : http_(http), source_(source), url_(url), pad_(pad), heading_(heading) {
        event_.name = name;
        const bool sd = target == StorageId::SdCard;
        event_.destination = sd ? "SD card" : "Internal storage";
        Result rc = sd && copying ? fsOpenSdCardFileSystem(&storage_) :
            fsOpenContentStorageFileSystem(&storage_, sd ? FsContentStorageId_SdCard : FsContentStorageId_User);
        if (R_FAILED(rc) && sd && !copying) rc = fsOpenSdCardFileSystem(&storage_);
        storageOpen_ = R_SUCCEEDED(rc);
    }

    ~InstallObserver() override {
        if (storageOpen_) fsFsClose(&storage_);
    }

    bool physicalCancel() {
        if (finishing_) return false;
        padUpdate(&pad_);
        canceled_ |= (padGetButtonsDown(&pad_) & HidNpadButton_B) != 0;
        return canceled_;
    }

    void onPhase(Phase phase, const char* detail) override {
        setPhase(dbi::install::phaseName(phase), phase == Phase::ImportTicket || phase == Phase::Commit,
                 0, detail);
    }

    void setPhase(const char* phase, bool finishing = false, uint64_t total = 0, const char* detail = "") {
        event_.phase = phase;
        event_.item = detail;
        event_.written = 0;
        event_.total = total;
        event_.rate = 0;
        processedSample_ = 0;
        processedAt_ = Clock::now();
        finishing_ |= finishing;
        update();
    }

    void onBytesProcessed(uint64_t done, uint64_t total) override {
        event_.written = done;
        event_.total = total;
    }

    void onContentPlan(uint64_t bytes, size_t files) override {
        event_.contentTotal = bytes;
        event_.filesTotal = files;
    }

    void onContentComplete(uint64_t bytes) override {
        completedBytes_ += std::min(bytes, event_.contentTotal - completedBytes_);
        ++event_.filesDone;
        event_.written = 0;
        event_.total = 0;
    }

    bool shouldCancel() override {
        physicalCancel();
        if (!canceled_ && !connectionLost_ && Clock::now() - lastUpdate_ >= std::chrono::seconds(1))
            update();
        return canceled_ || connectionLost_;
    }

    bool update() {
        sample(false);
        lastUpdate_ = Clock::now();
        drawJob(heading_, event_, phaseLabel(event_.phase), finishing_ ? "" : "B  Cancel");
        std::string response;
        if (!sendStatus(http_, url_, event_, response)) connectionLost_ = true;
        else if (!finishing_) canceled_ |= response == "cancel";
        return !connectionLost_ && !canceled_;
    }

    bool connectionLost() const { return connectionLost_; }
    bool canceled() const { return canceled_; }
    Status result() {
        sample(true);
        return event_;
    }

private:
    void sample(bool forceSpace) {
        const auto now = Clock::now();
        event_.elapsed = std::chrono::duration_cast<std::chrono::seconds>(now - started_).count();
        event_.received = source_.bytesReceived();
        if (source_.size()) event_.sourceSize = source_.size();
        event_.contentDone = completedBytes_ + std::min(event_.written, event_.contentTotal - completedBytes_);
        if (now - processedAt_ >= std::chrono::seconds(1)) {
            event_.rate = event_.written >= processedSample_ ?
                (event_.written - processedSample_) / std::chrono::duration<double>(now - processedAt_).count() : 0;
            processedAt_ = now;
            processedSample_ = event_.written;
        }
        if (now - receivedAt_ >= std::chrono::seconds(1)) {
            event_.receiveRate = (event_.received - receivedSample_) /
                std::chrono::duration<double>(now - receivedAt_).count();
            receivedAt_ = now;
            receivedSample_ = event_.received;
        }
        if (storageOpen_ && (forceSpace || now - spaceAt_ >= std::chrono::seconds(1))) {
            s64 available = 0, capacity = 0;
            event_.freeSpace = 0;
            event_.capacity = 0;
            if (R_SUCCEEDED(fsFsGetFreeSpace(&storage_, "/", &available)) && available >= 0 &&
                R_SUCCEEDED(fsFsGetTotalSpace(&storage_, "/", &capacity)) && capacity > 0) {
                event_.freeSpace = available;
                event_.capacity = capacity;
            }
            spaceAt_ = now;
        }
    }

    SessionClient& http_;
    HttpFileSource& source_;
    const std::string& url_;
    PadState& pad_;
    const char* heading_;
    Status event_;
    FsFileSystem storage_{};
    bool storageOpen_ = false;
    const Clock::time_point started_ = Clock::now();
    Clock::time_point lastUpdate_{};
    Clock::time_point spaceAt_{};
    Clock::time_point receivedAt_ = started_;
    Clock::time_point processedAt_ = started_;
    uint64_t receivedSample_ = 0;
    uint64_t processedSample_ = 0;
    uint64_t completedBytes_ = 0;
    bool canceled_ = false;
    bool connectionLost_ = false;
    bool finishing_ = false;
};

Status install(SessionClient& http, const std::string& job, StorageId target, std::string_view name, PadState& pad) {
    dbi::log::reset();
    auto statusUrl = job + "/status";
    HttpFileSource package(http, job + "/package");
    InstallObserver observer(http, package, statusUrl, pad, target, name, "Installing package");
    if (!observer.update()) {
        auto result = observer.result();
        result.state = observer.canceled() ? "canceled" : "failed";
        result.message = observer.canceled() ? "Install canceled" : "Lost the connection to NXKit";
        return result;
    }

    http.cancelRangesWhen(+[](void* state) {
        return static_cast<InstallObserver*>(state)->physicalCancel();
    }, &observer);
    if (!package.probe()) {
        http.cancelRangesWhen(nullptr, nullptr);
        auto result = observer.result();
        result.state = observer.canceled() ? "canceled" : "failed";
        result.message = observer.canceled() ? "Install canceled" : "Could not read package from NXKit";
        return result;
    }
    const auto exitLock = appletLockExit();
    dbi::install::NcmBackend backend;
    dbi::install::Installer installer(backend);
    installer.setObserver(&observer);
    const auto outcome = installer.installPackage(package, target);
    if (R_SUCCEEDED(exitLock)) appletUnlockExit();
    http.cancelRangesWhen(nullptr, nullptr);
    auto result = observer.result();
    if (outcome.ok) {
        result.state = outcome.recordPublished ? "complete" : "partial";
        result.phase = "commit";
        result.message = outcome.recordPublished ? "Title installed" : "Content committed but the HOME menu record could not be updated";
    } else {
        const bool canceled = !observer.connectionLost() && (outcome.cancelled || observer.canceled());
        result.state = canceled ? "canceled" : "failed";
        result.phase = dbi::install::phaseName(outcome.failedPhase);
        result.message = observer.connectionLost() ? "Lost the connection to NXKit" :
                         canceled ? "Install canceled" : outcome.error;
        if (!outcome.storageRestored) result.message += ". Storage cleanup was incomplete.";
        if (outcome.ticketsImported) result.message += ". Imported tickets may remain.";
    }
    result.diagnostic = "NCAs written " + std::to_string(outcome.ncasWritten) +
        ", reused " + std::to_string(outcome.ncasReused) + ", metadata " + std::to_string(outcome.metasStaged);
    auto failures = dbi::log::diagnostics();
    if (!failures.empty()) result.diagnostic += " | " + failures;
    return result;
}

Status copyFile(SessionClient& client, const std::string& job, uint64_t size, const std::string& destination,
                std::string_view digest, PadState& pad) {
    const auto url = job + "/status";
    const bool update = !digest.empty();
    const auto slash = destination.find_last_of('/');
    const auto name = std::string_view(destination).substr(slash == std::string::npos ? 0 : slash + 1);
    HttpFileSource file(client, job + "/package");
    InstallObserver observer(client, file, url, pad, StorageId::SdCard, name,
                             update ? "Updating companion" : "Receiving file", true);
    observer.setPhase("copy-file", false, size);
    std::string error = "Could not read file from NXKit";
    if (!observer.shouldCancel() && (size == 0 || file.probe())) {
        error = nxkit::receiveFile(file, size, destination, digest,
            [&](uint64_t bytes) {
                observer.onBytesProcessed(bytes, size);
                return !observer.shouldCancel();
            }, [&] {
                observer.setPhase(update ? "update-companion" : "save-file", true);
            });
    }
    auto result = observer.result();
    if (error.empty()) {
        result.state = "complete";
        result.message = update ? "Companion updated. Exit and reopen it from Homebrew Menu." : "File saved to the SD card";
        return result;
    }
    result.message = std::move(error);
    result.state = observer.canceled() ? "canceled" : "failed";
    if (observer.canceled()) result.message = "File transfer canceled";
    if (observer.connectionLost()) result.message = "Lost the connection to NXKit";
    return result;
}

Status deleteTitle(uint64_t titleId) {
    Status result;
    result.state = "failed";
    result.phase = "delete";
    u64 currentProgram = 0;
    if (R_SUCCEEDED(svcGetInfo(&currentProgram, InfoType_ProgramId, CUR_PROCESS_HANDLE, 0)) &&
        currentProgram == titleId) {
        result.message = "Close this title and reopen NXKit Companion from another title or Album.";
        return result;
    }

    auto rc = nsInitialize();
    if (R_SUCCEEDED(rc)) {
        rc = nsDeleteApplicationCompletely(titleId);
        nsExit();
    }
    if (R_SUCCEEDED(rc)) {
        result.state = "complete";
        result.message = "Deleted installed software";
    } else {
        char code[24];
        std::snprintf(code, sizeof code, "0x%08x", rc);
        result.message = std::string("Horizon could not delete the installed software (") + code + ").";
        result.diagnostic = result.message;
    }
    return result;
}

void runSession(SessionClient& http, const std::string& base, PadState& pad, const std::string& nroPath,
                std::string lastMessage = "Use Browse installed titles or Install titles on the computer.") {
    std::optional<AutoSleepGuard> transferSleepGuard;
    std::string pendingResultUrl;
    Status pendingResult;
    Catalog catalog;
    uint64_t catalogRevision = 0;
    bool interrupted = false;
    auto nextPoll = Clock::now();
    Clock::time_point nextStorage{};
    Tone tone = Tone::Success;
    auto showConnected = [&] {
        if (*pendingResult.destination) drawJob("Connected", pendingResult, lastMessage, "B  Disconnect", tone);
        else draw("Connected", lastMessage, "B  Disconnect", tone, pendingResult.diagnostic);
    };
    auto showResult = [&] {
        lastMessage = pendingResult.message;
        const std::string_view result(pendingResult.state);
        tone = result == "complete" ? Tone::Success : result == "failed" ? Tone::Error : Tone::Warning;
    };
    showConnected();
    while (appletMainLoop() && http.available()) {
        refreshBattery();
        padUpdate(&pad);
        if (padGetButtonsDown(&pad) & HidNpadButton_B) {
            if (!pendingResultUrl.empty()) {
                std::string response;
                sendStatus(http, pendingResultUrl, pendingResult, response);
            }
            break;
        }

        if (Clock::now() < nextPoll) {
            svcSleepThread(16000000);
            continue;
        }
        nextPoll = Clock::now() + std::chrono::milliseconds(500);

        if (!pendingResultUrl.empty()) {
            std::string response;
            if (sendStatus(http, pendingResultUrl, pendingResult, response))
                pendingResultUrl.clear();
            // A failed status report can be retried while the session is idle.
            transferSleepGuard.reset();
        }
        if (pendingResultUrl.empty()) {
            if (Clock::now() >= nextStorage) {
                std::string reply;
                long code = 0;
                http.post(base + "/storage", nxkit::storageInfo(), form, nullptr, reply, code);
                nextStorage = Clock::now() + std::chrono::seconds(10);
            }
            char buffer[512];
            HttpResponse response;
            if (!http.get(base + "/poll", nullptr, buffer, sizeof buffer, response)) {
                if (!interrupted)
                    draw("Connection interrupted", "Waiting for NXKit to respond.", "B  Disconnect", Tone::Warning);
                interrupted = true;
            } else if (response.status == 404 || response.status == 401) {
                break;
            } else if (response.status == 200) {
                std::string_view action{buffer, response.length};
                uint64_t id = 0;
                if (action.substr(0, 8) == "catalog " && idNumber(action.substr(8), id)) {
                    if (id != catalogRevision) {
                        catalog = readCatalog();
                        catalogRevision = id;
                    }
                    const auto warning = "X-NXKit-Warning: " + catalog.warning.substr(0, 240);
                    std::string reply;
                    long code = 0;
                    if (http.post(base + "/catalog/" + std::to_string(id), catalog.records, text,
                                  catalog.warning.empty() ? nullptr : warning.c_str(), reply, code) && code == 204) {
                        catalog.records.clear();
                    }
                } else if (action.substr(0, 8) == "artwork ") {
                    action.remove_prefix(8);
                    uint64_t titleId = 0;
                    if (parseCatalogTitle(action, id, titleId)) {
                        std::string icon, reply;
                        long code = 0;
                        if (id == catalogRevision && std::binary_search(catalog.ids.begin(), catalog.ids.end(), titleId))
                            icon = readTitleIcon(titleId);
                        const auto url = base + "/artwork/" + std::to_string(id) + '/' + std::string(action.substr(action.size() - 16));
                        if (http.post(url, icon, jpeg, nullptr, reply, code) && code == 204) {
                            nextPoll = Clock::now();
                            if (!interrupted) continue;
                        }
                    }
                } else if (action.substr(0, 7) == "delete ") {
                    action.remove_prefix(7);
                    const auto space = action.find(' ');
                    if (space != std::string_view::npos && idNumber(action.substr(0, space), id)) {
                        uint64_t revision = 0, titleId = 0;
                        pendingResult = {};
                        pendingResult.state = "failed";
                        pendingResult.phase = "delete";
                        pendingResult.message = "Refresh the installed title list and try again.";
                        if (parseCatalogTitle(action.substr(space + 1), revision, titleId) && revision == catalogRevision &&
                            std::binary_search(catalog.ids.begin(), catalog.ids.end(), titleId)) {
                            pendingResult = deleteTitle(titleId);
                        }
                        pendingResultUrl = base + "/jobs/" + std::to_string(id) + "/status";
                        nextStorage = Clock::time_point{};
                        nextPoll = Clock::now();
                        showResult();
                    }
                } else if (action.substr(0, 8) == "inspect " && idNumber(action.substr(8), id)) {
                    AutoSleepGuard sleepGuard;
                    const auto url = base + "/inspect/" + std::to_string(id);
                    HttpFileSource package(http, url + "/package");
                    const auto info = package.probe() ? nxkit::inspectPackage(package) : "error=Could+not+read+the+package";
                    std::string reply;
                    long code = 0;
                    http.post(url, info, form, nullptr, reply, code);
                } else if (action.substr(0, 8) == "folders ") {
                    action.remove_prefix(8);
                    const auto newline = action.find('\n');
                    if (newline != std::string_view::npos && idNumber(action.substr(0, newline), id)) {
                        std::vector<std::string> folders;
                        std::string listing;
                        if (nxkit::listSdFolders(action.substr(newline + 1), folders)) {
                            listing = "ok\n";
                            for (const auto& name : folders) listing += name + '\n';
                        } else {
                            listing = "error\nCould not list this SD card folder";
                        }
                        std::string reply;
                        long code = 0;
                        http.post(base + "/folders/" + std::to_string(id), listing, text, nullptr, reply, code);
                    }
                } else if (action.substr(0, 8) == "install ") {
                    action.remove_prefix(8);
                    auto space = action.find(' '), newline = action.find('\n');
                    if (space < newline && newline != std::string_view::npos &&
                        idNumber(action.substr(0, space), id)) {
                        const auto target = action.substr(space + 1, newline - space - 1);
                        if (target == "sd" || target == "nand") {
                            const auto job = base + "/jobs/" + std::to_string(id);
                            transferSleepGuard.emplace();
                            pendingResult = install(http, job,
                                target == "sd" ? StorageId::SdCard : StorageId::NandUser, action.substr(newline + 1), pad);
                            pendingResultUrl = job + "/status";
                            nextStorage = Clock::time_point{};
                            showResult();
                        }
                    }
                } else if (action.substr(0, 5) == "copy " || action.substr(0, 7) == "update ") {
                    const bool update = action.front() == 'u';
                    action.remove_prefix(update ? 7 : 5);
                    const auto space = action.find(' '), newline = action.find('\n');
                    uint64_t size = 0;
                    if (space < newline && newline != std::string_view::npos &&
                        idNumber(action.substr(0, space), id) &&
                        parseNumber(action.substr(space + 1, newline - space - 1), size)) {
                        const auto detail = action.substr(newline + 1);
                        const auto job = base + "/jobs/" + std::to_string(id);
                        if (update && (!isHex(detail, 64) || size == 0)) {
                            pendingResult = {};
                            pendingResult.state = "failed";
                            pendingResult.message = "Invalid companion update information";
                        } else {
                            transferSleepGuard.emplace();
                            pendingResult = copyFile(http, job, size, update ? nroPath : std::string(detail),
                                                     update ? detail : std::string_view{}, pad);
                        }
                        pendingResultUrl = job + "/status";
                        nextStorage = Clock::time_point{};
                        showResult();
                    }
                }
                showConnected();
                interrupted = false;
            } else if (response.status == 204 && interrupted) {
                showConnected();
                interrupted = false;
            }
        }
    }
}

bool pairAndRun(SessionClient& client, const std::string& url, const std::string& origin,
                PadState& pad, const std::string& nroPath, std::string& notice) {
    std::string token;
    long status = 0;
    draw("Pairing", "Connecting to the computer.", "");
    if (!client.post(url, deviceInfo(), form, nullptr, token, status) || status != 200 || !isHex(token, 32)) {
        notice = status == 409 ? "Start a new session or update the companion." :
                 "Pairing failed. Check the connection and start pairing in NXKit.";
        return false;
    }
    runSession(client, origin + "/v1/session/" + token, pad, nroPath);
    notice = client.available() ? "Session ended. Choose a connection to start again." :
                                  "Connection interrupted. Choose a connection to try again.";
    return true;
}

bool usbCanceled(void* context) {
    if (!appletMainLoop()) return true;
    refreshBattery();
    auto& pad = *static_cast<PadState*>(context);
    padUpdate(&pad);
    return (padGetButtonsDown(&pad) & HidNpadButton_B) != 0;
}

const char* usbStateName(UsbState state) {
    switch (state) {
        case UsbState_Detached: return "Detached";
        case UsbState_Attached: return "Attached";
        case UsbState_Powered: return "Powered";
        case UsbState_Default: return "Reset";
        case UsbState_Address: return "Address assigned";
        case UsbState_Configured: return "Configured";
        case UsbState_Suspended: return "Suspended";
        default: return "Unknown";
    }
}

std::string usbDiagnostic(Result rc, UsbState state, UsbState& furthest) {
    if (R_FAILED(rc)) {
        char message[60];
        std::snprintf(message, sizeof message, "Could not read USB state (0x%08x)", rc);
        return message;
    }
    if (state <= UsbState_Configured && state > furthest) furthest = state;

    std::string detail = usbStateName(state);
    UsbDeviceSpeed speed{};
    if (R_SUCCEEDED(usbDsGetSpeed(&speed))) {
        switch (speed) {
            case UsbDeviceSpeed_Low: detail += " / 1.5 Mb/s"; break;
            case UsbDeviceSpeed_Full: detail += " / 12 Mb/s"; break;
            case UsbDeviceSpeed_High: detail += " / 480 Mb/s"; break;
            case UsbDeviceSpeed_Super: detail += " / 5 Gb/s"; break;
            default: break;
        }
    }
    if (state < furthest) detail += std::string(" / Reached ") + usbStateName(furthest);
    return detail;
}

void connectUSB(PadState& pad, const std::string& nroPath, std::string& notice) {
    nxkit::UsbBulk cable;
    const auto rc = cable.init();
    if (R_FAILED(rc)) {
        char message[80];
        std::snprintf(message, sizeof message, "USB initialization failed (0x%08x).", rc);
        notice = message;
        return;
    }
    std::string previous;
    UsbState furthest = UsbState_Detached;
    while (true) {
        UsbState state = UsbState_Detached;
        const auto stateResult = usbDsGetState(&state);
        auto diagnostic = usbDiagnostic(stateResult, state, furthest);
        if (R_SUCCEEDED(stateResult) && state == UsbState_Configured) {
            draw("USB device configured", "Select Connect USB in NXKit on the computer.",
                 "B  Back", Tone::Success, diagnostic);
            break;
        }
        if (diagnostic != previous) {
            const auto message = R_SUCCEEDED(stateResult) && state == UsbState_Detached ?
                "USB-C to USB-C not working? Try a USB-A to USB-C data cable." :
                "Waiting for the computer to configure USB.";
            draw("USB connection", message, "B  Back", Tone::Normal, diagnostic);
            previous = std::move(diagnostic);
        }
        if (usbCanceled(&pad)) return;
        svcSleepThread(50000000);
    }
    if (!cable.waitForDesktop(usbCanceled, &pad)) {
        notice = cable.error();
        return;
    }
    nxkit::UsbClient client(cable);
    pairAndRun(client, "/pair", "", pad, nroPath, notice);
}

WiFiTarget findDesktop(PadState& pad, std::string& notice) {
    draw("Finding computers", "Looking for NXKit on the local network.", "");
    auto computers = nxkit::findComputers();
    if (computers.empty()) {
        notice = "No computers found. Start pairing in NXKit, or press X to enter its address.";
        return {};
    }
    size_t selection = 0;
    if (!chooseComputer(computers, pad, selection)) return {};
    const auto& computer = computers[selection];
    const auto address = computer.address + ':' + std::to_string(computer.port);
    return {"http://" + address, computer.name, {}, address};
}

std::string pairingMAC(std::string_view key, std::string_view message) {
    u8 bytes[32];
    hmacSha256CalculateMac(bytes, key.data(), key.size(), message.data(), message.size());
    constexpr char hex[] = "0123456789abcdef";
    std::string result;
    result.reserve(sizeof bytes * 2);
    for (auto value : bytes) {
        result += hex[value >> 4];
        result += hex[value & 15];
    }
    return result;
}

std::string pairingPath(std::string_view id) {
    return "sdmc:/switch/nxkit/pairing-" + std::string(id) + ".key";
}

std::string rememberedKey(std::string_view id) {
    FILE* file = std::fopen(pairingPath(id).c_str(), "rb");
    if (!file) return {};
    char key[64];
    const size_t size = std::fread(key, 1, sizeof key, file);
    const bool extra = std::fgetc(file) != EOF;
    std::fclose(file);
    if (size != sizeof key || extra || !isHex({key, size}, 64)) return {};
    return {key, size};
}

bool writeSetting(const char* path, std::string_view value) {
    mkdir("sdmc:/switch/nxkit", 0777);
    FILE* file = std::fopen(path, "wb");
    if (!file) return false;
    const bool written = std::fwrite(value.data(), 1, value.size(), file) == value.size();
    const bool closed = std::fclose(file) == 0;
    return written && closed;
}

bool rememberKey(std::string_view id, std::string_view key) {
    const auto path = pairingPath(id);
    const auto temp = path + ".tmp";
    if (writeSetting(temp.c_str(), key) && std::rename(temp.c_str(), path.c_str()) == 0) return true;
    std::remove(temp.c_str());
    return false;
}

std::string readWiFiAddress(const char* path) {
    FILE* file = std::fopen(path, "rb");
    if (!file) return {};
    char bytes[addressInputLimit + 1];
    const size_t size = std::fread(bytes, 1, sizeof bytes, file);
    const bool complete = std::feof(file) && !std::ferror(file);
    std::fclose(file);
    std::string_view host;
    uint64_t port = 0;
    const std::string_view value(bytes, size);
    if (!complete || !parseWiFiAddress(value, host, port)) return {};
    return std::string(value);
}

std::string rememberedAddress() {
    auto address = readWiFiAddress(lastAddressPath);
    if (address.empty()) address = readWiFiAddress(lastAddressBackup);
    return address;
}

bool keepPreviousAddress() {
    // Horizon requires the destination to be clear before renaming a file.
    // Keep the previous address readable if the update is interrupted.
    struct stat existing{};
    if (stat(lastAddressPath, &existing) != 0) return errno == ENOENT;
    if (!S_ISREG(existing.st_mode)) return false;
    if (std::remove(lastAddressBackup) != 0 && errno != ENOENT) return false;
    return std::rename(lastAddressPath, lastAddressBackup) == 0;
}

bool rememberAddress(std::string_view address) {
    constexpr char temp[] = "sdmc:/switch/nxkit/last-address.txt.tmp";
    if (writeSetting(temp, address) && keepPreviousAddress() && std::rename(temp, lastAddressPath) == 0) {
        std::remove(lastAddressBackup);
        return true;
    }
    std::remove(temp);
    return false;
}

void pairWiFi(CurlHttpClient& http, WiFiTarget target, PadState& pad, const std::string& nroPath,
              std::string& lastAddress, std::string& notice) {
    draw("Connecting to NXKit", "Checking for a remembered pairing.", "");
    char identity[80];
    HttpResponse response;
    if (!http.get(target.origin + "/v1/identity", nullptr, identity, sizeof identity, response) ||
        response.status != 200 || response.length != 65 || identity[32] != '\n' ||
        !isHex({identity, 32}, 32) || !isHex({identity + 33, 32}, 32)) {
        notice = "Could not read the desktop identity. Check Wi-Fi and update NXKit on the computer.";
        return;
    }
    const std::string id(identity, 32), nonce(identity + 33, 32);
    const std::string key = rememberedKey(id);
    const auto endpoint = target.origin + "/v1/wifi/pair";
    std::string reply;
    long status = 0;
    bool cached = !key.empty() && target.pin.empty();
    if (cached) {
        const auto proof = pairingMAC(key, "NXKit Wi-Fi client " + nonce);
        if (!http.post(endpoint, deviceInfo() + "&proof=" + proof, form, nullptr, reply, status)) {
            notice = "Could not reconnect. Check Wi-Fi and start pairing in NXKit.";
            return;
        }
        cached = status != 401;
    }
    if (!cached) {
        const std::string title = "Pair with " + target.name;
        if (target.pin.empty() && !enterText(title.c_str(), "Enter the four-digit code shown in NXKit.", 4, target.pin, true))
            return;
        if (!validPIN(target.pin)) {
            notice = "Enter the four-digit pairing code from NXKit.";
            return;
        }
        draw("Pairing", "Connecting to the computer.", "");
        if (!http.post(endpoint, deviceInfo() + "&pin=" + target.pin, form, nullptr, reply, status)) {
            notice = "Pairing failed. Check the Wi-Fi connection.";
            return;
        }
    }
    if (status != 200 || reply.size() != 97 || reply[32] != '\n' ||
        !isHex(std::string_view(reply).substr(0, 32), 32) ||
        !isHex(std::string_view(reply).substr(33), 64)) {
        notice = status == 429 ? "Too many attempts. Wait one minute to try again." :
                 status == 409 ? "Start a new Wi-Fi pairing session in NXKit." :
                 status == 401 ? "Incorrect pairing code." : "Invalid response from NXKit.";
        return;
    }
    const auto token = reply.substr(0, 32);
    const auto proof = std::string_view(reply).substr(33);
    if (cached && proof != pairingMAC(key, "NXKit Wi-Fi server " + nonce + " " + token)) {
        notice = "The desktop could not verify its remembered pairing.";
        return;
    }
    const bool remembered = cached || rememberKey(id, proof);
    lastAddress = std::move(target.address);
    const bool addressSaved = rememberAddress(lastAddress);
    runSession(http, target.origin + "/v1/session/" + token, pad, nroPath,
               !remembered ? "Connected. The pairing could not be saved to the SD card." :
               !addressSaved ? "Connected. The Wi-Fi address could not be saved to the SD card." :
                               "Use Browse installed titles or Install titles on the computer.");
    notice = "Session ended. Choose a connection to start again.";
}

void connectWiFi(PadState& pad, bool discover, std::string& lastAddress, const std::string& nroPath, std::string& notice) {
    const Result rc = socketInitializeDefault();
    if (R_FAILED(rc)) {
        char message[80];
        std::snprintf(message, sizeof message, "Network initialization failed (0x%08x).", rc);
        notice = message;
        return;
    }
    {
        WiFiTarget target;
        if (discover) {
            target = findDesktop(pad, notice);
        } else {
            auto address = lastAddress;
            if (enterText("NXKit pairing address", "Enter a hostname or IP and port.", addressInputLimit, address)) {
                target = manualTarget(address);
                if (target.origin.empty()) notice = "Enter the hostname or IP address and port shown in NXKit.";
            }
        }
        if (!target.origin.empty()) {
            CurlHttpClient http(4);
            pairWiFi(http, std::move(target), pad, nroPath, lastAddress, notice);
        }
    }
    socketExit();
}

}

int main(int argc, char** argv) {
    const auto nroPath = nxkit::companionPath(argc > 0 ? argv[0] : nullptr);
    appConsole = consoleInit(nullptr);
    batteryServiceReady = R_SUCCEEDED(psmInitialize());
    padConfigureInput(1, HidNpadStyleSet_NpadStandard);
    PadState pad;
    padInitializeDefault(&pad);

    constexpr char startNotice[] = "Open Tools > Connected Switch in NXKit on your computer.";
    auto lastAddress = rememberedAddress();
    std::string notice = startNotice;
    bool redraw = true;
    while (appletMainLoop()) {
        if (redraw) {
            draw("Connect to NXKit", notice, "Y  USB     A  Find on Wi-Fi     X  Enter address     +  Exit",
                 notice == startNotice ? Tone::Normal : Tone::Warning);
            redraw = false;
        } else {
            refreshBattery();
        }
        svcSleepThread(16000000);
        padUpdate(&pad);
        const auto buttons = padGetButtonsDown(&pad);
        if (buttons & HidNpadButton_Plus) break;
        if (buttons & HidNpadButton_Y) {
            connectUSB(pad, nroPath, notice);
        } else if (buttons & (HidNpadButton_A | HidNpadButton_X)) {
            connectWiFi(pad, (buttons & HidNpadButton_A) != 0, lastAddress, nroPath, notice);
        } else {
            continue;
        }
        redraw = true;
    }
    if (batteryServiceReady) psmExit();
    consoleExit(nullptr);
    return 0;
}
