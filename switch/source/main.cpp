#include "catalog.h"
#include "firmware.h"
#include "rollback.h"
#include "discovery.h"
#include "save_backup.h"
#include "sd_copy.h"
#include "storage_info.h"
#include "usb_client.h"
#include "open-dbi/http/http_client.h"
#include "open-dbi/install/ncm_backend.h"
#include "open-dbi/log/log.h"

#include <switch.h>

#include <algorithm>
#include <atomic>
#include <cerrno>
#include <charconv>
#include <chrono>
#include <cstdio>
#include <memory>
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
constexpr const char* companionVersion = "1.23";
constexpr size_t diagnosticLimit = 720;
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
constexpr const char* cyanBlock = "\x1b[48;2;99;221;241m";
constexpr const char* coralBlock = "\x1b[48;2;255;126;142m";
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

std::string consoleFilename(std::string_view name, size_t width) {
    if (name.size() <= width) return consoleText(name);
    constexpr std::string_view ellipsis = "...";
    if (width <= ellipsis.size()) return std::string(ellipsis.substr(0, width));

    const auto available = width - ellipsis.size();
    auto suffixLength = available / 2;
    const auto separator = name.find_last_of("/\\");
    const auto base = separator == std::string_view::npos ? 0 : separator + 1;
    const auto extension = name.find_last_of('.');
    if (extension != std::string_view::npos && extension > base && extension + 1 < name.size()) {
        const auto extensionLength = name.size() - extension;
        if (extensionLength <= available) suffixLength = std::max(suffixLength, extensionLength);
    }

    // Keep partial UTF-8 characters out of both cuts.
    auto prefixEnd = available - suffixLength;
    auto suffixStart = name.size() - suffixLength;
    auto continuation = [&](size_t offset) { return (static_cast<unsigned char>(name[offset]) & 0xc0) == 0x80; };
    while (prefixEnd && continuation(prefixEnd)) --prefixEnd;
    while (suffixStart < name.size() && continuation(suffixStart)) ++suffixStart;

    std::string shortened(name.substr(0, prefixEnd));
    shortened.append(ellipsis);
    shortened.append(name.substr(suffixStart));
    return consoleText(shortened);
}

PrintConsole* appConsole = nullptr;
bool batteryServiceReady = false;
Clock::time_point nextBatteryRead = Clock::time_point::min();
std::string batteryText = "Battery --%?";

const char* batteryColor = logColor;

bool sampleBattery() {
    const auto now = Clock::now();
    if (!batteryServiceReady || now < nextBatteryRead) return false;
    nextBatteryRead = now + std::chrono::seconds(1);

    std::string label = "Battery ";
    batteryColor = logColor;
    u32 percentage = 0;
    if (R_SUCCEEDED(psmGetBatteryChargePercentage(&percentage))) {
        batteryColor = statusColor(percentage <= 10 ? Tone::Error : percentage <= 20 ? Tone::Warning : Tone::Success);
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
    const int column = appConsole->windowWidth - fieldWidth - 3;
    printf("\x1b[4;%dH%s%*s%s", column, batteryColor, fieldWidth, batteryText.c_str(), reset);
}

void refreshBattery() {
    if (!sampleBattery()) return;
    // Preserve the cursor while repainting the battery field.
    printf("\x1b[s");
    printBatteryStatus();
    printf("\x1b[u");
    consoleUpdate(nullptr);
}

constexpr char sessionEnded[] = "Session ended. Choose a connection to start again.";

// libnx uses an 80 x 45 grid of square cells. Paint runs of spaces so the
// wordmark is solid without depending on extended characters in the font.
struct LogoRow { std::string_view nx, kit; };

void logoPart(std::string_view pixels, const char* color) {
    while (!pixels.empty()) {
        const bool filled = pixels.front() == '#';
        const auto length = std::min(pixels.size(), pixels.find_first_not_of(pixels.front()));
        printf("%s%*s%s", filled ? color : "", int(length), "", filled ? reset : "");
        pixels.remove_prefix(length);
    }
}

template<size_t N>
void drawLogo(int row, const LogoRow (&logo)[N], int gap) {
    const int width = int(logo[0].nx.size() + logo[0].kit.size()) + gap;
    for (const auto& line : logo) {
        printf("\x1b[%d;%dH", row++, (appConsole->windowWidth - width) / 2 + 1);
        logoPart(line.nx, cyanBlock);
        printf("%*s", gap, "");
        logoPart(line.kit, coralBlock);
    }
}

void beginScreen() {
    sampleBattery();
    consoleClear();
    printf("\x1b[4;5H%sv%s%s", logColor, companionVersion, reset);
    printBatteryStatus();
}

void centered(int row, std::string_view text, const char* color) {
    const int column = std::max(1, (appConsole->windowWidth - int(text.size())) / 2 + 1);
    printf("\x1b[%d;%dH%s%.*s%s", row, column, color, int(text.size()), text.data(), reset);
}

void drawHome(std::string_view notice) {
    static constexpr LogoRow logo[] = {
        {"##    ##  ##    ##", "##    ##     ##           "},
        {"###   ##   ##  ## ", "##   ##      ##      ##   "},
        {"####  ##    ####  ", "##  ##               ##   "},
        {"## ## ##     ##   ", "#####      ####    #######"},
        {"##  ####    ####  ", "##  ##       ##      ##   "},
        {"##   ###   ##  ## ", "##   ##      ##      ##   "},
        {"##    ##  ##    ##", "##    ##   ######     ####"},
    };

    beginScreen();
    drawLogo(6, logo, 2);
    centered(14, "C O M P A N I O N", reset);
    centered(18, "Open Tools > Connected Switch in NXKit on your computer.", reset);

    auto action = [](int row, char button, const char* label, const char* hint) {
        printf("\x1b[%d;11H%s %c %s  %-18s%s%s%s", row, controlColor, button, reset, label, logColor, hint, reset);
    };
    action(22, 'Y', "Connect via USB", "Use a USB data cable");
    action(26, 'A', "Find on Wi-Fi", "Start Wi-Fi pairing in NXKit");
    action(30, 'X', "Enter address", "Type a hostname or IP and port");

    if (!notice.empty()) {
        centered(35, consoleText(notice), statusColor(notice == sessionEnded ? Tone::Normal : Tone::Warning));
    }
    printf("\x1b[42;36H%s + %s  Exit", controlColor, reset);
    consoleUpdate(nullptr);
}

void screenHeader(const char* title, const char* controls) {
    static constexpr LogoRow compact[] = {
        {"#   # #   #", "#  #  #    #  "},
        {"##  #  # # ", "# #        #  "},
        {"# # #   #  ", "##   ##   ####"},
        {"#  ##  # # ", "# #   #    #  "},
        {"#   # #   #", "#  # ###    ##"},
    };
    beginScreen();
    drawLogo(2, compact, 2);
    centered(10, title, selectionColor);
    if (*controls) centered(42, std::string(" ") + controls + " ", controlColor);
}

// Wrap long messages inside the margins without moving the action footer.
void messageLines(int row, int last, std::string_view text, const char* color) {
    constexpr size_t width = 72;
    while (!text.empty() && row <= last) {
        if (row == last && text.size() > width) {
            centered(row, consoleFilename(text, width), color);
            break;
        }
        auto count = text.size();
        if (count > width) {
            const auto space = text.rfind(' ', width);
            const auto remaining = width * (last - row);
            count = space == std::string_view::npos || space == 0 || text.size() - space > remaining
                ? width : space;
        }
        centered(row++, text.substr(0, count), color);
        text.remove_prefix(count);
        if (!text.empty() && text.front() == ' ') text.remove_prefix(1);
    }
}

void drawDiagnostics(int row, std::string_view diagnostic) {
    if (diagnostic.empty()) return;
    centered(row, "Diagnostics", reset);
    messageLines(row + 2, 40, consoleText(diagnostic.substr(0, 520)), logColor);
}

void draw(const char* title, std::string_view detail, const char* controls, Tone tone = Tone::Normal,
          std::string_view diagnostic = {}) {
    screenHeader(title, controls);
    messageLines(17, 24, consoleText(detail), statusColor(tone));
    drawDiagnostics(27, diagnostic);
    consoleUpdate(nullptr);
}

bool chooseComputer(const std::vector<nxkit::Computer>& computers, PadState& pad, size_t& selection) {
    if (computers.size() == 1) return true;
    bool redraw = true;
    while (appletMainLoop()) {
        if (redraw) {
            screenHeader("Choose a computer", "Up / Down  Select     A  Continue     B  Back");
            // Discovery returns at most 12 computers, two rows per entry.
            for (size_t i = 0; i < computers.size(); ++i) {
                const auto& entry = computers[i];
                const bool selected = i == selection;
                printf("\x1b[%d;13H%s %c  %-32s   %-15s %s", 14 + 2 * int(i),
                       selected ? controlColor : reset, selected ? '>' : ' ',
                       consoleFilename(entry.name, 32).c_str(), entry.address.c_str(), reset);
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
        "&filecopy=1&foldercopy=1&filereplace=1&storage=1&artwork=1&deletion=1&rollback=1&launchreset=1&saves=1&sdfiles=1&disconnect=1";
}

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

bool sendStatus(SessionClient& http, const std::string& url, const Status& event, std::string& response) {
    auto body = std::string("state=") + event.state + "&phase=" + event.phase +
        "&written=" + std::to_string(event.written) + "&total=" + std::to_string(event.total) +
        "&message=" + encode(std::string_view(event.message).substr(0, 352)) +
        "&diagnostic=" + encode(std::string_view(event.diagnostic).substr(0, diagnosticLimit));
    if (!event.backupDigest.empty()) body += "&backup_hash=" + event.backupDigest;
    if (!event.fileDigest.empty()) body += "&file_hash=" + event.fileDigest;
    if (*event.destination || std::string_view(event.phase).substr(0, 5) == "save-") {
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
    if (phase == "copy-folder") return "Writing folder to the SD card";
    if (phase == "save-file") return "Saving file";
    if (phase == "save-folder") return "Saving folder";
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
    printf("      %-8s  %s%*s\x1b[48;2;40;56;73m%*s%s  %3.0f%%  %10s / %10s",
           label, cyanBlock, filled, "", width - filled, "", reset, fraction * 100,
           byteSize(done).c_str(), byteSize(total).c_str());
}

void drawJobRow(int row, const char* leftLabel, const std::string& leftValue,
                const char* rightLabel = "", const std::string& rightValue = {}) {
    printf("\x1b[%d;7H%s%-12s%s %17.17s        %s%-12s%s %17.17s",
           row, logColor, leftLabel, reset, leftValue.c_str(), logColor, rightLabel, reset, rightValue.c_str());
}

std::string displayRate(uint64_t bytesPerSecond, bool measured = false) {
    return bytesPerSecond || measured ? byteSize(bytesPerSecond) + "/s" : "-";
}

void drawJob(const char* heading, const Status& event, std::string_view message,
             const char* controls, Tone tone = Tone::Normal) {
    screenHeader(heading, controls);
    if (!event.name.empty()) centered(12, consoleFilename(event.name, 72), reset);
    const bool running = std::string_view(event.state) == "running";
    messageLines(14, running ? 16 : 19, consoleText(message), statusColor(tone));
    if (running && !event.item.empty()) centered(17, consoleFilename(event.item, 72), logColor);
    const bool folder = std::string_view(event.phase) == "copy-folder";
    const bool copying = folder || std::string_view(event.phase) == "copy-file";
    if (running && event.total) {
        printf("\x1b[19;1H");
        drawProgressBar(folder ? "Folder" : "File", event.written, event.total);
    }
    if (event.contentTotal) {
        printf("\x1b[21;1H");
        drawProgressBar("Content", event.contentDone, event.contentTotal);
    }
    if (running) {
        const auto eta = event.rate && event.written < event.total
            ? timeSpan(1 + (event.total - event.written - 1) / event.rate) : "-";
        const bool measured = copying && event.elapsed > 0;
        drawJobRow(24, copying ? "SD write" : "Processing", displayRate(event.rate, measured),
                   folder ? "Folder ETA" : "File ETA", eta);
        drawJobRow(26, "Transfer", displayRate(event.receiveRate, measured), "Elapsed", timeSpan(event.elapsed));
    } else {
        drawJobRow(24, "Elapsed", timeSpan(event.elapsed), "Destination", event.destination);
    }
    const auto sourceSize = event.sourceSize ? byteSize(event.sourceSize) : "-";
    const int storageRow = running || event.filesTotal ? 28 : 26;
    drawJobRow(storageRow, "Received", byteSize(event.received), "Source size", sourceSize);
    const auto freeSpace = event.capacity ? byteSize(event.freeSpace) : "-";
    const auto capacity = event.capacity ? byteSize(event.capacity) : "-";
    drawJobRow(storageRow + 2, "Free space", freeSpace, "Capacity", capacity);
    const auto files = event.filesTotal
        ? std::to_string(event.filesDone) + " / " + std::to_string(event.filesTotal) : "";
    if (running) drawJobRow(32, "Destination", event.destination, files.empty() ? "" : "Files", files);
    else if (!files.empty()) drawJobRow(26, "Files", files);
    drawDiagnostics(running ? 34 : 31, event.diagnostic);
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
        mutexInit(&progressMutex_);
        condvarInit(&progressChanged_);
        event_.name = name;
        const bool sd = target == StorageId::SdCard;
        event_.destination = sd ? "SD card" : "Internal storage";
        Result rc = sd && copying ? fsOpenSdCardFileSystem(&storage_) :
            fsOpenContentStorageFileSystem(&storage_, sd ? FsContentStorageId_SdCard : FsContentStorageId_User);
        if (R_FAILED(rc) && sd && !copying) rc = fsOpenSdCardFileSystem(&storage_);
        storageOpen_ = R_SUCCEEDED(rc);
    }

    ~InstallObserver() override {
        stopReporting();
        if (storageOpen_) fsFsClose(&storage_);
    }

    void startReporting() {
        if (canceled() || connectionLost()) return;
        reporterClient_ = http_.backgroundClient(stop_);
        if (!reporterClient_) return;
        // The reporter owns console rendering until result() joins it.
        const auto entry = +[](void* state) { static_cast<InstallObserver*>(state)->report(); };
        if (R_SUCCEEDED(threadCreate(&reporter_, entry, this, nullptr, 0x20000, 0x2d, -2))) {
            if (R_SUCCEEDED(threadStart(&reporter_))) {
                reporting_ = true;
                return;
            }
            threadClose(&reporter_);
        }
        reporterClient_.reset();
    }

    bool physicalCancel() {
        if (finishing_) return false;
        padUpdate(&pad_);
        if (padGetButtonsDown(&pad_) & HidNpadButton_B) canceled_ = true;
        return canceled();
    }

    void onPhase(Phase phase, const char* detail) override {
        setPhase(dbi::install::phaseName(phase), phase == Phase::ImportTicket || phase == Phase::Commit,
                 0, detail);
    }

    void setPhase(const char* phase, bool finishing = false, uint64_t total = 0, const char* detail = "") {
        mutexLock(&progressMutex_);
        event_.phase = phase;
        event_.item = detail;
        event_.written = 0;
        event_.total = total;
        phaseStarted_ = Clock::now();
        ++phaseRevision_;
        if (finishing) {
            finishing_ = true;
            urgent_ = true;
            condvarWakeOne(&progressChanged_);
        }
        mutexUnlock(&progressMutex_);
        if (!reporting_) update();
    }

    void onBytesProcessed(uint64_t done, uint64_t total) override {
        mutexLock(&progressMutex_);
        event_.written = done;
        event_.total = total;
        mutexUnlock(&progressMutex_);
    }

    bool confirmFirmware(uint32_t required) override {
        const auto version = nxkit::versionText(required);
        setPhase("firmware", false, 0, version.c_str());
        // Keep sending progress on both transports while awaiting a decision.
        while (!shouldCancel()) {
            if (firmwareApproved_) return true;
            if (confirmOnConsole_ && (padGetButtonsDown(&pad_) & HidNpadButton_A)) return true;
            svcSleepThread(16000000);
        }
        return false;
    }

    void onContentPlan(uint64_t bytes, size_t files) override {
        mutexLock(&progressMutex_);
        event_.contentTotal = bytes;
        event_.filesTotal = files;
        mutexUnlock(&progressMutex_);
    }

    void onContentComplete(uint64_t bytes) override {
        mutexLock(&progressMutex_);
        completedBytes_ += std::min(bytes, event_.contentTotal - completedBytes_);
        ++event_.filesDone;
        event_.written = 0;
        event_.total = 0;
        mutexUnlock(&progressMutex_);
    }

    bool shouldCancel() override {
        physicalCancel();
        if (!reporting_ && !canceled() && !connectionLost() && Clock::now() - lastUpdate_ >= refreshInterval)
            update();
        return canceled() || connectionLost();
    }

    bool update() { return publish(http_); }

    bool connectionLost() const { return connectionLost_; }
    bool canceled() const { return canceled_; }
    Status result() {
        stopReporting();
        return sample(true);
    }

private:
    static constexpr auto refreshInterval = std::chrono::milliseconds(500);

    void report() {
        auto next = lastUpdate_ + refreshInterval;
        mutexLock(&progressMutex_);
        while (!stop_.load(std::memory_order_relaxed)) {
            const auto now = Clock::now();
            if (!urgent_ && now < next) {
                const auto wait = std::chrono::duration_cast<std::chrono::nanoseconds>(next - now);
                condvarWaitTimeout(&progressChanged_, &progressMutex_, wait.count());
                continue;
            }
            urgent_ = false;
            mutexUnlock(&progressMutex_);
            if (!publish(*reporterClient_)) return;
            next = lastUpdate_ + refreshInterval;
            mutexLock(&progressMutex_);
        }
        mutexUnlock(&progressMutex_);
    }

    void stopReporting() {
        if (!reporting_) return;
        mutexLock(&progressMutex_);
        stop_.store(true, std::memory_order_relaxed);
        condvarWakeOne(&progressChanged_);
        mutexUnlock(&progressMutex_);
        threadWaitForExit(&reporter_);
        threadClose(&reporter_);
        reporting_ = false;
        reporterClient_.reset();
    }

    bool publish(SessionClient& client) {
        auto event = sample(false);
        lastUpdate_ = Clock::now();
        if (stop_.load(std::memory_order_relaxed)) return false;
        const bool warning = std::string_view(event.phase) == "firmware";
        if (!warning) drawJob(heading_, event, phaseLabel(event.phase), finishing_ ? "" : "B  Cancel");
        std::string response;
        const bool ok = sendStatus(client, url_, event, response);
        if (stop_.load(std::memory_order_relaxed)) return false;
        if (!ok) connectionLost_ = true;
        else if (!finishing_ && response == "cancel") canceled_ = true;
        else if (warning) {
            if (response == "firmware-approved") firmwareApproved_ = true;
            else {
                // Older desktops always reply "continue". That is not consent.
                const bool local = response == "continue";
                draw("Firmware warning", "Requires Horizon " + event.item + ". Switch runs " +
                     nxkit::versionText(hosversionGet()) + ". Game may not launch.",
                     local ? "A  Install anyway    B  Cancel" : "Confirm in NXKit on the computer    B  Cancel",
                     Tone::Warning);
                confirmOnConsole_ = local;
            }
        }
        return !connectionLost() && !canceled();
    }

    Status sample(bool forceSpace) {
        mutexLock(&progressMutex_);
        auto event = event_;
        event.contentDone = completedBytes_ + std::min(event.written, event.contentTotal - completedBytes_);
        if (sampledPhase_ != phaseRevision_) {
            sampledPhase_ = phaseRevision_;
            processedSample_ = 0;
            processedRate_ = 0;
            processedAt_ = phaseStarted_;
        }
        mutexUnlock(&progressMutex_);
        const auto now = Clock::now();
        event.elapsed = std::chrono::duration_cast<std::chrono::seconds>(now - started_).count();
        event.received = source_.transferBytesReceived();
        event.sourceSize = source_.size();
        if (now - processedAt_ >= std::chrono::seconds(1)) {
            processedRate_ = event.written >= processedSample_ ?
                (event.written - processedSample_) / std::chrono::duration<double>(now - processedAt_).count() : 0;
            processedAt_ = now;
            processedSample_ = event.written;
        }
        if (now - receivedAt_ >= std::chrono::seconds(1)) {
            receivedRate_ = (event.received - receivedSample_) /
                std::chrono::duration<double>(now - receivedAt_).count();
            receivedAt_ = now;
            receivedSample_ = event.received;
        }
        if (storageOpen_ && (forceSpace || now - spaceAt_ >= std::chrono::seconds(1))) {
            s64 available = 0, capacity = 0;
            freeSpace_ = 0;
            capacity_ = 0;
            if (R_SUCCEEDED(fsFsGetFreeSpace(&storage_, "/", &available)) && available >= 0 &&
                R_SUCCEEDED(fsFsGetTotalSpace(&storage_, "/", &capacity)) && capacity > 0) {
                freeSpace_ = available;
                capacity_ = capacity;
            }
            spaceAt_ = now;
        }
        event.rate = processedRate_;
        event.receiveRate = receivedRate_;
        event.freeSpace = freeSpace_;
        event.capacity = capacity_;
        return event;
    }

    SessionClient& http_;
    HttpFileSource& source_;
    const std::string& url_;
    PadState& pad_;
    const char* heading_;
    Status event_;
    Mutex progressMutex_{};
    CondVar progressChanged_{};
    Thread reporter_{};
    std::unique_ptr<SessionClient> reporterClient_;
    std::atomic<bool> stop_{false};
    bool reporting_ = false;
    bool urgent_ = false;
    FsFileSystem storage_{};
    bool storageOpen_ = false;
    const Clock::time_point started_ = Clock::now();
    Clock::time_point lastUpdate_{};
    Clock::time_point spaceAt_{};
    Clock::time_point receivedAt_ = started_;
    Clock::time_point processedAt_ = started_;
    Clock::time_point phaseStarted_ = started_;
    uint64_t phaseRevision_ = 0;
    uint64_t sampledPhase_ = 0;
    uint64_t receivedSample_ = 0;
    uint64_t processedSample_ = 0;
    uint64_t receivedRate_ = 0;
    uint64_t processedRate_ = 0;
    uint64_t freeSpace_ = 0;
    uint64_t capacity_ = 0;
    uint64_t completedBytes_ = 0;
    std::atomic<bool> canceled_{false};
    std::atomic<bool> connectionLost_{false};
    std::atomic<bool> finishing_{false};
    std::atomic<bool> firmwareApproved_{false}, confirmOnConsole_{false};
};

Status install(SessionClient& http, const std::string& job, StorageId target, std::string_view name, PadState& pad) {
    const auto started = Clock::now();
    dbi::log::reset();
    auto statusUrl = job + "/status";
    HttpFileSource package(http, job + "/package");
    InstallObserver observer(http, package, statusUrl, pad, target, name, "Installing package");
    dbi::install::NcmBackend backend;
    auto resultWithDiagnostics = [&](const dbi::install::InstallResult& outcome) {
        auto result = observer.result();
        const auto total = Clock::now() - started;
        const auto fetch = package.fetchTime();
        const auto fetchWait = package.fetchWaitTime();
        const auto decompress = outcome.nczTimings.decompress;
        const auto reencrypt = outcome.nczTimings.reencrypt;
        const auto write = backend.writeTime();
        const auto hash = backend.hashTime();
        const auto other = total - fetchWait - decompress - reencrypt - write - hash;
        auto seconds = [](Clock::duration duration) { return std::chrono::duration<double>(duration).count(); };

        char timings[384];
        std::snprintf(timings, sizeof timings,
                      "Install timings (%s): total %.3fs, fetch %.3fs, fetch wait %.3fs, Zstd %.3fs, AES-CTR %.3fs, "
                      "write %.3fs, SHA-256 %.3fs, other %.3fs, %zu range requests, %zu content writes, "
                      "%llu bytes received, %llu bytes written",
                      result.destination, seconds(total), seconds(fetch), seconds(fetchWait), seconds(decompress),
                      seconds(reencrypt), seconds(write), seconds(hash), seconds(other),
                      package.fetchCount(), backend.writeCount(),
                      static_cast<unsigned long long>(package.bytesReceived()),
                      static_cast<unsigned long long>(backend.bytesWritten()));
        result.diagnostic = "NCAs written " + std::to_string(outcome.ncasWritten) +
            ", reused " + std::to_string(outcome.ncasReused) + ", metadata " + std::to_string(outcome.metasStaged) +
            " | " + timings;
        const auto failures = dbi::log::diagnostics();
        if (!failures.empty()) {
            const auto keep = std::min(failures.size(), diagnosticLimit - result.diagnostic.size() - 3);
            result.diagnostic += " | " + failures.substr(failures.size() - keep);
        }
        return result;
    };
    if (!observer.update()) {
        auto result = resultWithDiagnostics({});
        result.state = observer.canceled() ? "canceled" : "failed";
        result.message = observer.canceled() ? "Install canceled" : "Lost the connection to NXKit";
        return result;
    }
    observer.startReporting();

    http.cancelRangesWhen(+[](void* state) {
        return static_cast<InstallObserver*>(state)->physicalCancel();
    }, &observer);
    package.cancelWaitWhen(+[](void* state) {
        return static_cast<InstallObserver*>(state)->shouldCancel();
    }, &observer);
    if (!package.probe()) {
        http.cancelRangesWhen(nullptr, nullptr);
        auto result = resultWithDiagnostics({});
        result.state = observer.canceled() ? "canceled" : "failed";
        result.message = observer.canceled() ? "Install canceled" : "Could not read package from NXKit";
        return result;
    }
    const auto exitLock = appletLockExit();
    dbi::install::Installer installer(backend);
    installer.setObserver(&observer);
    const auto outcome = installer.installPackage(package, target, hosversionGet() & 0xffffff);
    package.close();
    if (R_SUCCEEDED(exitLock)) appletUnlockExit();
    http.cancelRangesWhen(nullptr, nullptr);
    auto result = resultWithDiagnostics(outcome);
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
    return result;
}

Status copyToSD(SessionClient& client, const std::string& job, uint64_t size, const std::string& destination,
                std::string_view digest, bool folder, bool overwrite, PadState& pad) {
    const auto started = Clock::now();
    const auto url = job + "/status";
    const bool update = !digest.empty();
    const auto slash = destination.find_last_of('/');
    const auto name = std::string_view(destination).substr(slash == std::string::npos ? 0 : slash + 1);
    HttpFileSource file(client, job + "/package", /*copyMode=*/true);
    const auto heading = update ? "Updating companion" : folder ? "Receiving folder" : "Receiving file";
    InstallObserver observer(client, file, url, pad, StorageId::SdCard, name, heading, true);
    observer.setPhase(folder ? "copy-folder" : "copy-file", false, size);
    observer.startReporting();
    client.cancelRangesWhen(+[](void* state) {
        return static_cast<InstallObserver*>(state)->physicalCancel();
    }, &observer);
    file.cancelWaitWhen(+[](void* state) {
        return static_cast<InstallObserver*>(state)->shouldCancel();
    }, &observer);
    std::string error = folder ? "Could not read folder from NXKit" : "Could not read file from NXKit";
    bool archiveFailed = false;
    nxkit::FileReplacement replacement;
    if (!observer.shouldCancel() && (size == 0 || file.probe())) {
        const auto progress = [&](uint64_t bytes) {
            observer.onBytesProcessed(bytes, size);
            return !observer.shouldCancel();
        };
        const auto finalizing = [&] {
            observer.setPhase(update ? "update-companion" : folder ? "save-folder" : "save-file", true);
        };
        if (folder) {
            error = nxkit::receiveFolder(file, size, destination, archiveFailed, progress, finalizing);
        } else {
            error = nxkit::receiveFile(file, size, destination, digest, progress, finalizing, overwrite ? &replacement : nullptr);
        }
    }
    file.close();
    client.cancelRangesWhen(nullptr, nullptr);
    auto result = observer.result();
    const auto elapsed = std::chrono::duration<double>(Clock::now() - started).count();
    const auto fetchWait = std::chrono::duration<double>(file.fetchWaitTime()).count();
    char timings[192];
    std::snprintf(timings, sizeof timings,
                  "Copy timings: %.2fs elapsed, %.2fs waiting for data, %zu range requests, %zu range readers, %llu bytes received",
                  elapsed, fetchWait, file.fetchCount(), file.rangeReaders(),
                  static_cast<unsigned long long>(file.transferBytesReceived()));
    result.diagnostic = timings;
    if (error.empty()) {
        result.state = archiveFailed || !replacement.warning.empty() ? "partial" : "complete";
        if (folder) {
            result.message = archiveFailed ? "Folder saved, but the Switch could not set its archive bit" : "Folder saved to the SD card";
        } else if (replacement.replaced) {
            result.message = replacement.warning.empty() ? "File replaced on the SD card" : std::move(replacement.warning);
        } else {
            result.message = update ? "Companion updated. Exit and reopen it from Homebrew Menu." : "File saved to the SD card";
        }
        return result;
    }
    result.message = std::move(error);
    result.state = observer.canceled() ? "canceled" : "failed";
    if (observer.canceled()) result.message = folder ? "Folder transfer canceled" : "File transfer canceled";
    if (observer.connectionLost()) result.message = "Lost the connection to NXKit";
    return result;
}

Status downloadSDFile(SessionClient& http, const std::string& job, std::string_view path, PadState& pad) {
    Status result;
    result.phase = "sd-download";
    Clock::time_point reported{};
    bool canceled = false, lost = false;
    const auto progress = [&](uint64_t bytes, uint64_t total) {
        result.written = bytes;
        result.total = total;
        padUpdate(&pad);
        canceled = !appletMainLoop() || (padGetButtonsDown(&pad) & HidNpadButton_B);
        if (canceled) return false;
        const auto now = Clock::now();
        if (reported != Clock::time_point{} && now - reported < std::chrono::milliseconds(300)) return true;
        reported = now;
        draw("Copying file to the computer", byteSize(bytes) + " / " + byteSize(total), "B  Cancel");
        std::string reply;
        lost = !sendStatus(http, job + "/status", result, reply);
        canceled = reply == "cancel";
        return !lost && !canceled;
    };
    const auto send = [&](uint64_t offset, std::string_view chunk) {
        std::string reply;
        long code = 0;
        lost = !http.post(job + "/file/" + std::to_string(offset), chunk, "Content-Type: application/octet-stream",
                          nullptr, reply, code);
        canceled = code == 409 && reply.find("Transfer canceled") == 0;
        return !lost && code == 204;
    };
    result.message = nxkit::sendSdFile(path, result.fileDigest, progress, send);
    result.state = canceled ? "canceled" : result.message.empty() ? "complete" : "failed";
    if (canceled) result.message = "File download canceled";
    else if (lost) result.message = "Lost the connection to NXKit";
    else if (result.message.empty()) result.message = "File saved to the computer";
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

Status transferSaves(SessionClient& http, const std::string& job, bool restore, uint64_t size,
                     std::string_view selection, PadState& pad) {
    Status status;
    status.phase = restore ? "save-restore" : "save-export";
    status.total = size;
    const auto heading = restore ? "Restoring saves" : "Exporting saves";
    const auto started = Clock::now();
    Clock::time_point reported{};
    bool canceled = false, lost = false;
    const auto progress = [&](uint64_t bytes, uint32_t done, uint32_t total, std::string_view item) {
        if (!appletMainLoop()) canceled = true;
        padUpdate(&pad);
        if (padGetButtonsDown(&pad) & HidNpadButton_B) canceled = true;
        const auto now = Clock::now();
        if (canceled || lost) return false;
        if (now - reported < std::chrono::milliseconds(300)) return true;
        reported = now;
        status.written = bytes;
        status.filesDone = done;
        status.filesTotal = total;
        status.elapsed = std::chrono::duration_cast<std::chrono::seconds>(now - started).count();
        status.item = item;
        const auto detail = total ? std::to_string(done) + " / " + std::to_string(total) +
            " saves   |   " + byteSize(bytes) : std::string("Preparing saves...");
        draw(heading, detail, "B  Cancel");
        std::string reply;
        lost = !sendStatus(http, job + "/status", status, reply);
        canceled = reply == "cancel";
        return !lost && !canceled;
    };
    const auto exitLock = appletLockExit();
    nxkit::SaveResult result;
    if (progress(0, 0, 0, {})) {
        if (restore) {
            HttpFileSource source(http, job + "/package");
            result = nxkit::restoreSaves(source, size, selection, progress);
        } else {
            result = nxkit::exportSaves(http, job, selection, progress);
        }
    }
    if (R_SUCCEEDED(exitLock)) appletUnlockExit();
    status.written = std::max(status.written, result.bytes);
    status.filesDone = result.completed;
    const auto count = std::to_string(result.completed) + (result.completed == 1 ? " save" : " saves");
    canceled = canceled || result.error.substr(0, 15) == "Export canceled";
    if (!canceled && !lost && result.error.empty()) {
        status.state = "complete";
        status.total = status.written;
        status.message = count + (restore ? " restored" : " exported");
        status.backupDigest = std::move(result.digest);
    } else {
        const bool partial = restore && result.completed > 0;
        status.state = partial ? "partial" : canceled ? "canceled" : "failed";
        status.message = lost ? "Lost the connection to NXKit" : canceled ? "Save operation canceled" : result.error;
        if (partial) status.message = count + " restored. " + status.message;
    }
    return status;
}

bool confirmRemoval(SessionClient& http, const std::string& url, PadState& pad, const std::string& code) {
    Status warning;
    warning.phase = "launch-warning";
    warning.message = code;
    warning.diagnostic = dbi::log::diagnostics();
    draw("Game may need an update", "Choose in NXKit on your computer. Restoring in 2 minutes if unanswered.",
         "B  Restore update", Tone::Warning);
    const auto deadline = Clock::now() + std::chrono::minutes(2);
    while (appletMainLoop() && http.available() && Clock::now() < deadline) {
        padUpdate(&pad);
        if (padGetButtonsDown(&pad) & HidNpadButton_B) break;
        std::string reply;
        if (!sendStatus(http, url, warning, reply)) break;
        if (reply == "remove-update" && Clock::now() < deadline) {
            draw("Finishing update removal", "Keeping the remaining version", "Do not turn off the console");
            dbi::log::line("launch warning accepted");
            return true;
        }
        if (reply != "wait") break;
        svcSleepThread(500'000'000);
    }
    draw("Restoring update", "Keeping the installed update", "Do not turn off the console");
    dbi::log::line("launch warning restoring update");
    return false;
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
            http.beginDisconnect();
            std::string response;
            if (!pendingResultUrl.empty()) {
                sendStatus(http, pendingResultUrl, pendingResult, response);
            }
            long code = 0;
            http.post(base + "/disconnect", {}, form, nullptr, response, code);
            break;
        }

        if (Clock::now() < nextPoll) {
            svcSleepThread(16000000);
            continue;
        }
        nextPoll = Clock::now() + std::chrono::milliseconds(500);

        if (!pendingResultUrl.empty()) {
            std::string response;
            if (sendStatus(http, pendingResultUrl, pendingResult, response)) {
                pendingResultUrl.clear();
                const bool backup = response == "backup-failed" || response == "backup-canceled";
                const bool download = response == "download-failed" || response == "download-canceled";
                if (backup || download) {
                    const bool canceled = response == "backup-canceled" || response == "download-canceled";
                    pendingResult.state = canceled ? "canceled" : "failed";
                    if (backup) {
                        pendingResult.message = canceled ? "Save export canceled" :
                            "NXKit could not save the backup on the computer";
                    } else {
                        pendingResult.message = canceled ? "File download canceled" :
                            "NXKit could not save the file on the computer";
                    }
                    showResult();
                    showConnected();
                }
            }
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
                if (http.ended()) break;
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
                } else if (action.substr(0, 6) == "saves " && idNumber(action.substr(6), id)) {
                    std::string reply;
                    long code = 0;
                    http.post(base + "/saves/" + std::to_string(id), nxkit::saveInventory(), text, nullptr, reply, code);
                } else if (action.substr(0, 12) == "save-export " || action.substr(0, 13) == "save-restore ") {
                    const bool restore = action.substr(0, 13) == "save-restore ";
                    action.remove_prefix(restore ? 13 : 12);
                    const auto space = action.find(' ');
                    if (space != std::string_view::npos && idNumber(action.substr(0, space), id)) {
                        auto selection = action.substr(space + 1);
                        uint64_t size = 0;
                        const auto newline = selection.find('\n');
                        const auto job = base + "/jobs/" + std::to_string(id);
                        if (restore && (newline == std::string_view::npos || !idNumber(selection.substr(0, newline), size))) {
                            pendingResult = {};
                            pendingResult.state = "failed";
                            pendingResult.message = "Invalid save restore information";
                        } else {
                            if (restore) selection.remove_prefix(newline + 1);
                            transferSleepGuard.emplace();
                            pendingResult = transferSaves(http, job, restore, size, selection, pad);
                        }
                        pendingResultUrl = job + "/status";
                        showResult();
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
                } else if (action.substr(0, 7) == "delete " || action.substr(0, 9) == "rollback " ||
                           action.substr(0, 14) == "reset-version ") {
                    const auto command = action.substr(0, action.find(' '));
                    const bool deleting = command == "delete";
                    const bool reset = command == "reset-version";
                    action.remove_prefix(command.size() + 1);
                    const auto space = action.find(' ');
                    if (space != std::string_view::npos && idNumber(action.substr(0, space), id)) {
                        uint64_t revision = 0, titleId = 0;
                        pendingResult = {};
                        pendingResult.state = "failed";
                        pendingResultUrl = base + "/jobs/" + std::to_string(id) + "/status";
                        pendingResult.phase = deleting ? "delete" : reset ? "reset-version" : "rollback";
                        pendingResult.message = "Refresh the installed title list and try again.";
                        action.remove_prefix(space + 1);
                        const auto newline = action.find('\n');
                        if (deleting == (newline == std::string_view::npos) &&
                            parseCatalogTitle(action.substr(0, newline), revision, titleId) && revision == catalogRevision &&
                            std::binary_search(catalog.ids.begin(), catalog.ids.end(), titleId)) {
                            if (deleting) {
                                pendingResult = deleteTitle(titleId);
                            } else if (catalog.warning.empty()) {
                                AutoSleepGuard sleepGuard;
                                draw(reset ? "Resetting required version" : "Removing game update",
                                     "Checking installed versions", "Do not turn off the console");
                                if (R_SUCCEEDED(appletLockExit())) {
                                    const auto expected = action.substr(newline + 1);
                                    const auto result = reset ? nxkit::resetRequiredVersion(titleId, expected) :
                                        nxkit::rollbackUpdate(titleId, expected, [&](const std::string& code) {
                                            return confirmRemoval(http, pendingResultUrl, pad, code);
                                        });
                                    appletUnlockExit();
                                    pendingResult.state = result.state;
                                    pendingResult.message = result.message;
                                    pendingResult.diagnostic = dbi::log::diagnostics();
                                } else {
                                    pendingResult.message = "Could not lock the session. No changes made.";
                                }
                            }
                            catalogRevision = 0;
                        }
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
                } else if (action.substr(0, 8) == "folders " || action.substr(0, 8) == "sd-list ") {
                    const bool includeFiles = action.front() == 's';
                    action.remove_prefix(8);
                    const auto newline = action.find('\n');
                    if (newline != std::string_view::npos && idNumber(action.substr(0, newline), id)) {
                        const auto listing = nxkit::listSdEntries(action.substr(newline + 1), includeFiles);
                        std::string reply;
                        long code = 0;
                        http.post(base + "/folders/" + std::to_string(id), listing, text, nullptr, reply, code);
                    }
                } else if (action.substr(0, 12) == "sd-download " || action.substr(0, 10) == "sd-delete ") {
                    const bool download = action.substr(0, 12) == "sd-download ";
                    action.remove_prefix(download ? 12 : 10);
                    const auto newline = action.find('\n');
                    if (newline != std::string_view::npos && idNumber(action.substr(0, newline), id)) {
                        const auto job = base + "/jobs/" + std::to_string(id);
                        const auto path = action.substr(newline + 1);
                        if (download) {
                            transferSleepGuard.emplace();
                            pendingResult = downloadSDFile(http, job, path, pad);
                        } else {
                            pendingResult = {};
                            pendingResult.phase = "sd-delete";
                            std::string reply;
                            if (sendStatus(http, job + "/status", pendingResult, reply) && reply == "continue") {
                                pendingResult.message = nxkit::deleteSdFile(path);
                                pendingResult.state = pendingResult.message.empty() ? "complete" : "failed";
                                if (pendingResult.message.empty()) pendingResult.message = "File deleted from the SD card";
                            } else {
                                pendingResult.state = "failed";
                                pendingResult.message = "Lost the connection to NXKit before deleting the file";
                            }
                        }
                        pendingResultUrl = job + "/status";
                        nextStorage = Clock::time_point{};
                        showResult();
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
                } else if (action.substr(0, 5) == "copy " || action.substr(0, 7) == "update " ||
                           action.substr(0, 12) == "copy-folder " || action.substr(0, 13) == "copy-replace ") {
                    const bool update = action.front() == 'u';
                    const bool folder = action.substr(0, 12) == "copy-folder ";
                    const bool overwrite = action.substr(0, 13) == "copy-replace ";
                    action.remove_prefix(action.find(' ') + 1);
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
                            pendingResult = copyToSD(http, job, size, update ? nroPath : std::string(detail),
                                                     update ? detail : std::string_view{}, folder, overwrite, pad);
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
    notice = client.ended() || client.available() ? sessionEnded :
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
    nxkit::UsbBulk cable(usbCanceled, &pad);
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
    if (!cable.waitForDesktop()) {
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
        notice = "No computers found. Start pairing in NXKit or press X to enter an address.";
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
        notice = "Could not read the desktop identity. Check Wi-Fi and update NXKit.";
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
    notice = sessionEnded;
}

void connectWiFi(PadState& pad, bool discover, std::string& lastAddress, const std::string& nroPath, std::string& notice) {
    auto config = *socketGetDefaultInitConfig();
    config.tcp_rx_buf_size = std::max(config.tcp_rx_buf_size, 256u * 1024);
    config.tcp_rx_buf_max_size = std::max(config.tcp_rx_buf_max_size, 1024u * 1024);
    Result rc = socketInitialize(&config);
    if (R_FAILED(rc)) rc = socketInitializeDefault();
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

    auto lastAddress = rememberedAddress();
    std::string notice;
    bool redraw = true;
    while (appletMainLoop()) {
        if (redraw) {
            drawHome(notice);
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
