#include "catalog.h"
#include "firmware.h"
#include "payload_catalog.h"
#include "rcm_inject.h"
#include "rollback.h"
#include "discovery.h"
#include "save_backup.h"
#include "sd_copy.h"
#include "storage_info.h"
#include "ui.h"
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
#include <condition_variable>
#include <cstdio>
#include <memory>
#include <mutex>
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
using ui::Controls;
using ui::Tone;
using ui::Status;
using ui::byteSize;
using ui::Action;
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

bool showKeyboard(const char* header, const char* guide, size_t limit, std::string& value, bool pin) {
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

// Only the main thread touches Borealis. The session and progress reporter
// publish value snapshots. A slow frame may skip intermediate progress.
class SessionUI {
    std::mutex mutex;
    std::condition_variable replied;
    std::function<void()> keyboard;
    std::optional<ui::Screen> next;
    std::optional<Action> input;
    Controls controls = Controls::Home;
    size_t index = 0;
    unsigned revision = 0, displayed = 0;

public:
    std::atomic<bool> stopping{false};
    std::atomic<bool> done{false};

    void publish(ui::Screen screen) {
        std::lock_guard lock(mutex);
        if (controls != screen.controls) {
            ++revision;
            controls = screen.controls;
            input.reset();
        }
        next = std::move(screen);
    }

    void press(Action action, size_t row) {
        std::lock_guard lock(mutex);
        if (displayed != revision || input || keyboard) return;
        input = action;
        index = row;
    }

    bool take(Action action, size_t* selection = nullptr) {
        std::lock_guard lock(mutex);
        if (input != action) return false;
        input.reset();
        if (selection) *selection = index;
        return true;
    }

    bool canceled() { return stopping || take(Action::Back); }

    bool prompt(const char* header, const char* guide, size_t limit, std::string& value, bool pin) {
        std::unique_lock lock(mutex);
        if (stopping) return false;
        bool accepted = false;
        keyboard = [&] { accepted = showKeyboard(header, guide, limit, value, pin); };
        replied.wait(lock, [&] { return !keyboard; });
        return accepted;
    }

    void update() {
        std::unique_lock lock(mutex);
        if (next) {
            ui::show(std::move(*next));
            next.reset();
            displayed = revision;
        }
        if (keyboard) {
            keyboard();
            keyboard = {};
            input.reset();
            replied.notify_one();
        }
    }

    void stop() {
        std::lock_guard lock(mutex);
        stopping = true;
        keyboard = {};
        replied.notify_one();
    }
};

SessionUI session;
constexpr char sessionEnded[] = "Session ended. Choose a connection to start again.";

bool enterText(const char* header, const char* guide, size_t limit, std::string& value, bool pin = false) {
    return session.prompt(header, guide, limit, value, pin);
}

void draw(const char* title, std::string_view detail, Controls controls, Tone tone = Tone::Normal,
          std::string_view diagnostic = {}) {
    session.publish({title, std::string(detail), controls, tone, std::string(diagnostic)});
}

bool chooseComputer(const std::vector<nxkit::Computer>& computers, SessionUI& pad, size_t& selection) {
    if (computers.size() == 1) return true;
    pad.publish(ui::picker(computers));
    while (!pad.canceled()) {
        if (pad.take(Action::Select, &selection)) return selection < computers.size();
        svcSleepThread(16000000);
    }
    return false;
}

std::string deviceInfo() {
    const auto version = hosversionGet();
    char firmware[40];
    std::snprintf(firmware, sizeof firmware, "%u.%u.%u", (version >> 16) & 255,
                  (version >> 8) & 255, version & 255);
    return std::string("protocol=1&version=") + ui::version + "&firmware=" + firmware +
        "&mode=" + (appletGetAppletType() == AppletType_Application ? "application" : "applet") +
        "&filecopy=1&foldercopy=1&filereplace=1&storage=1&artwork=1&deletion=1&rollback=1&launchreset=1&saves=1&sdfiles=1&sdmanage=1&disconnect=1";
}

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
    InstallObserver(SessionClient& http, HttpFileSource& source, const std::string& url, SessionUI& pad,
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
        // The reporter publishes progress snapshots until result() joins it.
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
        if (pad_.canceled()) canceled_ = true;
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
            if (confirmOnConsole_ && pad_.take(Action::Approve)) return true;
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
        if (!warning) {
            pad_.publish(ui::job(heading_, event, phaseLabel(event.phase),
                                 finishing_ ? Controls::None : Controls::Cancel));
        }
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
                     local ? Controls::Firmware : Controls::ConfirmDesktop,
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
    SessionUI& pad_;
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

Status install(SessionClient& http, const std::string& job, StorageId target, std::string_view name, SessionUI& pad) {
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
                std::string_view digest, bool folder, bool overwrite, SessionUI& pad) {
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

Status downloadSDFile(SessionClient& http, const std::string& job, std::string_view path, SessionUI& pad) {
    Status result;
    result.phase = "sd-download";
    Clock::time_point reported{};
    bool canceled = false, lost = false;
    const auto progress = [&](uint64_t bytes, uint64_t total) {
        result.written = bytes;
        result.total = total;
        canceled = pad.canceled();
        if (canceled) return false;
        const auto now = Clock::now();
        if (reported != Clock::time_point{} && now - reported < std::chrono::milliseconds(300)) return true;
        reported = now;
        draw("Copying file to the computer", byteSize(bytes) + " / " + byteSize(total), Controls::Cancel);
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
                     std::string_view selection, SessionUI& pad) {
    Status status;
    status.phase = restore ? "save-restore" : "save-export";
    status.total = size;
    const auto heading = restore ? "Restoring saves" : "Exporting saves";
    const auto started = Clock::now();
    Clock::time_point reported{};
    bool canceled = false, lost = false;
    const auto progress = [&](uint64_t bytes, uint32_t done, uint32_t total, std::string_view item) {
        if (pad.canceled()) canceled = true;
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
        draw(heading, detail, Controls::Cancel);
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

bool confirmRemoval(SessionClient& http, const std::string& url, SessionUI& pad, const std::string& code) {
    Status warning;
    warning.phase = "launch-warning";
    warning.message = code;
    warning.diagnostic = dbi::log::diagnostics();
    draw("Game may need an update", "Choose in NXKit on your computer. Restoring in 2 minutes if unanswered.",
         Controls::Restore, Tone::Warning);
    const auto deadline = Clock::now() + std::chrono::minutes(2);
    while (!pad.stopping && http.available() && Clock::now() < deadline) {
        if (pad.canceled()) break;
        std::string reply;
        if (!sendStatus(http, url, warning, reply)) break;
        if (reply == "remove-update" && Clock::now() < deadline) {
            draw("Finishing update removal", "Keeping the remaining version", Controls::Locked);
            dbi::log::line("launch warning accepted");
            return true;
        }
        if (reply != "wait") break;
        svcSleepThread(500'000'000);
    }
    draw("Restoring update", "Keeping the installed update", Controls::Locked);
    dbi::log::line("launch warning restoring update");
    return false;
}

void runSession(SessionClient& http, const std::string& base, SessionUI& pad, const std::string& nroPath,
                std::string lastMessage = "Choose a tool in NXKit on your computer.") {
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
        if (*pendingResult.destination) {
            pad.publish(ui::job("Connected", pendingResult, lastMessage, Controls::Disconnect, tone));
        } else {
            draw("Connected", lastMessage, Controls::Disconnect, tone, pendingResult.diagnostic);
        }
    };
    auto showResult = [&] {
        lastMessage = pendingResult.message;
        const std::string_view result(pendingResult.state);
        tone = result == "complete" ? Tone::Success : result == "failed" ? Tone::Error : Tone::Warning;
    };
    showConnected();
    while (!pad.stopping && http.available()) {
        if (pad.canceled()) {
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
                    draw("Connection interrupted", "Waiting for NXKit to respond.", Controls::Disconnect, Tone::Warning);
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
                                     "Checking installed versions", Controls::Locked);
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
                } else if (action.substr(0, 8) == "folders " || action.substr(0, 8) == "sd-list " || action.substr(0, 9) == "sd-list2 ") {
                    const bool includeFiles = action.front() == 's';
                    const bool metadata = action.substr(0, 9) == "sd-list2 ";
                    action.remove_prefix(metadata ? 9 : 8);
                    const auto newline = action.find('\n');
                    if (newline != std::string_view::npos && idNumber(action.substr(0, newline), id)) {
                        const auto listing = nxkit::listSdEntries(action.substr(newline + 1), includeFiles, metadata);
                        std::string reply;
                        long code = 0;
                        http.post(base + "/folders/" + std::to_string(id), listing, text, nullptr, reply, code);
                    }
                } else if (action.substr(0, 12) == "sd-download " || action.substr(0, 10) == "sd-delete " || action.substr(0, 8) == "sd-edit ") {
                    const bool download = action.substr(0, 12) == "sd-download ";
                    const bool edit = action.substr(0, 8) == "sd-edit ";
                    action.remove_prefix(download ? 12 : edit ? 8 : 10);
                    const auto newline = action.find('\n');
                    if (newline != std::string_view::npos && idNumber(action.substr(0, newline), id)) {
                        const auto job = base + "/jobs/" + std::to_string(id);
                        const auto path = action.substr(newline + 1);
                        if (download) {
                            transferSleepGuard.emplace();
                            pendingResult = downloadSDFile(http, job, path, pad);
                        } else {
                            pendingResult = {};
                            pendingResult.phase = edit ? "sd-edit" : "sd-delete";
                            std::string reply;
                            if (sendStatus(http, job + "/status", pendingResult, reply) && reply == "continue") {
                                pendingResult.message = edit ? nxkit::editSdEntry(path) : nxkit::deleteSdFile(path);
                                pendingResult.state = pendingResult.message.empty() ? "complete" : "failed";
                                if (pendingResult.message.empty()) pendingResult.message = edit ? "SD card updated" : "File deleted from the SD card";
                            } else {
                                pendingResult.state = "failed";
                                pendingResult.message = "Lost the connection to NXKit before updating the SD card";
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
                SessionUI& pad, const std::string& nroPath, std::string& notice) {
    std::string token;
    long status = 0;
    draw("Pairing", "Connecting to the computer.", Controls::None);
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
    return static_cast<SessionUI*>(context)->canceled();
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

void connectUSB(SessionUI& pad, const std::string& nroPath, std::string& notice) {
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
                 Controls::Back, Tone::Success, diagnostic);
            break;
        }
        if (diagnostic != previous) {
            const auto message = R_SUCCEEDED(stateResult) && state == UsbState_Detached ?
                "USB-C to USB-C not working? Try a USB-A to USB-C data cable." :
                "Waiting for the computer to configure USB.";
            draw("USB connection", message, Controls::Back, Tone::Normal, diagnostic);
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

WiFiTarget findDesktop(SessionUI& pad, std::string& notice) {
    draw("Finding computers", "Start Wi-Fi pairing in NXKit on your computer.", Controls::Back);
    auto computers = nxkit::findComputers();
    if (pad.canceled()) return {};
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

void pairWiFi(CurlHttpClient& http, WiFiTarget target, SessionUI& pad, const std::string& nroPath,
              std::string& lastAddress, std::string& notice) {
    draw("Connecting to NXKit", "Checking for a remembered pairing.", Controls::None);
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
        draw("Pairing", "Connecting to the computer.", Controls::None);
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
                               "Choose a tool in NXKit on your computer.");
    notice = sessionEnded;
}

void connectWiFi(SessionUI& pad, bool discover, std::string& lastAddress, const std::string& nroPath, std::string& notice) {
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

void injectFromSD(SessionUI& pad) {
    auto files = nxkit::listPayloadFiles("sdmc:");
    if (files.empty()) {
        draw("No payloads found", "Put reboot_payload.bin in /atmosphere or .bin files in /bootloader/payloads.",
             Controls::Back, Tone::Warning);
    } else {
        std::vector<ui::PayloadOption> options;
        options.reserve(files.size());
        for (const auto& file : files) options.push_back({file.name, file.path});
        pad.publish(ui::payloadPicker(options));
        while (!pad.stopping) {
            size_t selection = 0;
            if (pad.canceled()) return;
            if (pad.take(Action::Select, &selection) && selection < files.size()) {
                draw("Sending RCM payload", files[selection].name, Controls::None);
                auto result = nxkit::injectRcmPayload(files[selection].path);
                draw(result.sent ? "RCM trigger sent" : "RCM transfer failed", result.message,
                     Controls::Back, result.sent ? Tone::Warning : Tone::Error);
                break;
            }
            svcSleepThread(16000000);
        }
    }
    while (!pad.canceled()) {
        nxkit::pollRcmTrigger();
        svcSleepThread(16000000);
    }
}

void runCompanion(void* context) {
    const auto& nroPath = *static_cast<const std::string*>(context);
    auto lastAddress = rememberedAddress();
    std::string notice;
    while (!session.stopping) {
        session.publish(ui::home(notice, notice == sessionEnded ? Tone::Normal : Tone::Warning));
        notice.clear();
        while (!session.stopping) {
            nxkit::pollRcmTrigger();
            if (session.take(Action::Exit)) {
                session.done = true;
                return;
            }
            if (session.take(Action::USB)) {
                draw("USB connection", "Connecting to the computer.", Controls::Back);
                connectUSB(session, nroPath, notice);
                break;
            }
            if (session.take(Action::Payloads)) {
                injectFromSD(session);
                break;
            }
            bool discover = session.take(Action::Wifi);
            if (discover || session.take(Action::Address)) {
                connectWiFi(session, discover, lastAddress, nroPath, notice);
                break;
            }
            svcSleepThread(16000000);
        }
    }
    session.done = true;
}

bool batteryReady = false;

void sampleBattery() {
    if (!batteryReady) return;
    static auto next = Clock::time_point::min();
    if (Clock::now() < next) return;
    next = Clock::now() + std::chrono::seconds(1);
    ui::Battery value;
    u32 percent = 0;
    if (R_SUCCEEDED(psmGetBatteryChargePercentage(&percent)))
        value.percent = int(std::min(percent, 100u));
    PsmChargerType charger{};
    if (R_SUCCEEDED(psmGetChargerType(&charger)) &&
        (charger == PsmChargerType_EnoughPower || charger == PsmChargerType_LowPower)) {
        bool enabled = false;
        value.charging = R_SUCCEEDED(psmIsBatteryChargingEnabled(&enabled)) && enabled;
    }
    ui::battery(value);
}

}

// Keep sockets scoped to Wi-Fi sessions. Borealis' demo wrapper also
// initializes networking, which would override the companion's buffer sizes.
extern "C" void userAppInit() {
    plInitialize(PlServiceType_User);
    setsysInitialize();
    setInitialize();
    batteryReady = R_SUCCEEDED(psmInitialize());
    nifmInitialize(NifmServiceType_User);
    lblInitialize();
}

extern "C" void userAppExit() {
    lblExit();
    nifmExit();
    if (batteryReady) psmExit();
    setExit();
    setsysExit();
    plExit();
}

int main(int argc, char** argv) {
    auto nroPath = nxkit::companionPath(argc > 0 ? argv[0] : nullptr);
    if (R_FAILED(romfsInit())) return 1;
    bool ready = ui::start([](Action action, size_t row) { session.press(action, row); });
    // All UI assets are in memory now. Release the NRO before a session can replace it.
    romfsExit();
    if (!ready) return 1;
    Thread worker{};
    if (R_FAILED(threadCreate(&worker, runCompanion, &nroPath, nullptr, 0x100000, 0x2c, -2))) return 1;
    if (R_FAILED(threadStart(&worker))) {
        threadClose(&worker);
        return 1;
    }
    while (ui::frame()) {
        sampleBattery();
        session.update();
        if (session.done) ui::quit();
    }
    session.stop();
    threadWaitForExit(&worker);
    threadClose(&worker);
    return 0;
}
