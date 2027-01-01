#include "ui.h"
#include <borealis.hpp>
#include <algorithm>
#include <array>

namespace ui {
namespace {
using namespace brls;
constexpr int pageSize = 5;

Screen current = home();
Battery power;
Handler handler;
int selected = 0;
int icon = 0;
bool confirmCancel = false;

struct Palette {
    NVGcolor background, text, secondary, line, accent, selection, focus, green, amber, red;
};

const Palette dark{nvgRGB(45, 45, 45),    nvgRGB(250, 250, 250), nvgRGB(194, 196, 199), nvgRGB(100, 100, 100),
                   nvgRGB(56, 239, 208),  nvgRGB(31, 34, 39),    nvgRGB(102, 227, 233), nvgRGB(123, 226, 164),
                   nvgRGB(255, 207, 116), nvgRGB(255, 145, 133)};
const Palette light{nvgRGB(235, 235, 235), nvgRGB(36, 38, 41),    nvgRGB(83, 89, 94),  nvgRGB(189, 191, 193),
                    nvgRGB(37, 79, 204),   nvgRGB(252, 255, 248), nvgRGB(0, 156, 179), nvgRGB(16, 125, 77),
                    nvgRGB(150, 89, 0),    nvgRGB(175, 48, 33)};

struct Hint {
    const char* key;
    const char* label;
    Action action;
    int width;
};

std::vector<Hint> hints(Controls controls) {
    const Hint cancel{"B", "Cancel", Action::Back, 144};
    const Hint back{"B", "Back", Action::Back, 124};
    const Hint select{"A", "Select", Action::Select, 140};
    if (confirmCancel)
        return {{"B", "Continue", Action::Back, 168}, {"A", "Cancel transfer", Action::Approve, 236}};
    switch (controls) {
    case Controls::PreviewAddress:
        return {back, {"A", "Pair", Action::Approve, 120}};
    case Controls::Home:
        return {{"+", "Exit", Action::Exit, 110}, select};
    case Controls::Computers:
    case Controls::Payloads:
        return {back, select};
    case Controls::Disconnect:
        return {{"B", "Disconnect", Action::Back, 195}};
    case Controls::Back:
        return {back};
    case Controls::Restore:
        return {{"B", "Restore update", Action::Back, 240}};
    case Controls::Firmware:
        return {cancel, {"A", "Install anyway", Action::Approve, 230}};
    case Controls::ConfirmDesktop:
    case Controls::Cancel:
        return {cancel};
    default:
        return {};
    }
}

int rowCount() {
    if (current.controls == Controls::Home) return 4;
    if (current.controls == Controls::Payloads) return int(current.payloads.size());
    return int(current.computers.size());
}
int firstRow() {
    return (selected / pageSize) * pageSize;
}
int rowHeight() {
    return rowCount() > 3 ? 68 : 92;
}
int listTop() {
    return rowCount() > 3 ? 244 : 286;
}

void changePage(bool next) {
    if (rowCount() <= pageSize) return;
    int count = (rowCount() + pageSize - 1) / pageSize;
    selected = (selected / pageSize + count + (next ? 1 : -1)) % count * pageSize;
}

void refreshTargets();

void invoke(Action action) {
    if (confirmCancel && (action == Action::Back || action == Action::Approve)) {
        confirmCancel = false;
        refreshTargets();
        if (action == Action::Approve) handler(Action::Back, 0);
        return;
    }
    if (action == Action::Back && current.controls == Controls::Cancel) {
        confirmCancel = true;
        refreshTargets();
        return;
    }
    if (action == Action::Select && current.controls == Controls::Home) {
        constexpr Action shortcuts[]{Action::Wifi, Action::USB, Action::Address, Action::Payloads};
        action = shortcuts[selected];
    }
    handler(action, selected);
}

// Keep the hit areas alive across screen changes. A finger can still be
// down when a transfer finishes and a different footer takes its place.
class Target : public Box {
    std::function<void()> tap;
    bool pressed = false;

  public:
    Target() {
        setPositionType(PositionType::ABSOLUTE);
        addGestureRecognizer(new TapGestureRecognizer([this](TapGestureStatus state, Sound*) {
            if (state.state == GestureState::UNSURE) {
                pressed = true;
            } else {
                bool activate = pressed && state.state == GestureState::END;
                pressed = false;
                if (activate && tap) {
                    auto callback = tap;
                    callback();
                }
            }
        }));
    }
    void configure(float x, float y, float width, float height, std::function<void()> fn) {
        setVisibility(Visibility::VISIBLE);
        setPositionLeft(x);
        setPositionTop(y);
        setDimensions(width, height);
        pressed = false;
        tap = std::move(fn);
    }
    void hideTarget() {
        pressed = false;
        tap = {};
        setVisibility(Visibility::GONE);
    }
    void draw(NVGcontext* vg, float x, float y, float w, float h, Style, FrameContext*) override {
        if (!pressed) return;
        nvgBeginPath(vg);
        nvgRect(vg, x, y, w, h);
        nvgFillColor(vg, nvgRGBA(45, 192, 221, 65));
        nvgFill(vg);
    }
};

class Companion : public Box {
    std::array<Target*, pageSize + 4> areas;
    std::vector<Hint> footer;
    float scale = 1, offsetX = 0, offsetY = 0;
    int page = 0;
    NVGcontext* vg = nullptr;
    Palette p = dark;

    void rect(float x, float y, float w, float h, NVGcolor color, float radius = 0) {
        nvgBeginPath(vg);
        nvgRoundedRect(vg, x, y, w, h, radius);
        nvgFillColor(vg, color);
        nvgFill(vg);
    }

    void text(float x, float y, float size, const std::string& value, NVGcolor color, int align = NVG_ALIGN_LEFT,
              float limit = 0, bool symbol = false, bool keepEnd = false) {
        nvgFontFaceId(vg, Application::getFont(symbol ? FONT_MATERIAL_ICONS : FONT_REGULAR));
        nvgFontSize(vg, size);
        nvgTextAlign(vg, align | NVG_ALIGN_MIDDLE);
        nvgFillColor(vg, color);
        const char* start = value.c_str();
        if (limit && nvgTextBounds(vg, 0, 0, start, nullptr, nullptr) > limit) {
            const char* suffix = start + value.size();
            if (keepEnd) {
                const auto* end = suffix;
                while (suffix > start && end - suffix < 12) {
                    --suffix;
                    while (suffix > start && (static_cast<unsigned char>(*suffix) & 0xc0) == 0x80)
                        --suffix;
                }
                limit -= nvgTextBounds(vg, 0, 0, suffix, nullptr, nullptr);
            }
            NVGtextRow line;
            if (nvgTextBreakLines(vg, start, nullptr, limit - size, &line, 1)) {
                std::string clipped(start, line.end);
                while (!clipped.empty() && clipped.back() == ' ') clipped.pop_back();
                clipped += "…";
                clipped += suffix;
                nvgText(vg, x, y, clipped.c_str(), nullptr);
                return;
            }
        }
        nvgText(vg, x, y, start, nullptr);
    }

    void paragraph(int y, int size, const std::string& value, NVGcolor color, int lines) {
        if (lines <= 0 || value.empty()) return;
        nvgFontFaceId(vg, Application::getFont(FONT_REGULAR));
        nvgFontSize(vg, size);
        std::array<NVGtextRow, 10> rows;
        int count = nvgTextBreakLines(vg, value.c_str(), nullptr, 940, rows.data(), lines);
        for (int i = 0; i < count; i++) {
            auto& row = rows[i];
            std::string content(row.start, row.end);
            if (i == lines - 1 && *row.next) content += "…";
            text(640, y + i * (size + 7), size, content, color, NVG_ALIGN_CENTER, 962);
        }
    }

    NVGcolor tone() const {
        switch (current.tone) {
        case Tone::Error:
            return p.red;
        case Tone::Warning:
            return p.amber;
        case Tone::Success:
            return p.green;
        default:
            return p.secondary;
        }
    }

    void key(int x, int y, const char* label) {
        rect(x - 14, y - 14, 28, 28, p.text, 14);
        text(x, y, 20, label, p.background, NVG_ALIGN_CENTER);
    }

    void chrome() {
        rect(48, 95, 1184, 1, p.text);
        rect(48, 635, 1184, 1, p.text);
        nvgBeginPath(vg);
        nvgRoundedRect(vg, 69, 18, 60, 60, 12);
        nvgFillPaint(vg, nvgImagePattern(vg, 69, 18, 60, 60, 0, icon, 1));
        nvgFill(vg);
        text(147, 48, 30, "NXKit Companion", p.text);
        text(445, 50, 19, std::string("v") + version, p.secondary);
        auto c = power.percent < 0     ? p.secondary
                 : power.percent <= 10 ? p.red
                 : power.percent <= 20 ? p.amber
                                       : p.green;
        text(1156, 48, 23, power.percent < 0 ? "--%" : std::to_string(power.percent) + "%", c, NVG_ALIGN_RIGHT);
        rect(1169, 38, 38, 20, c, 3);
        rect(1171, 40, 34, 16, p.background, 2);
        rect(1209, 43, 3, 10, c);
        if (power.percent > 0) rect(1173, 42, power.percent * .30f, 12, c, 1);
        if (power.charging) text(1224, 48, 23, "+", c, NVG_ALIGN_CENTER);
        int right = 1224;
        for (auto it = footer.rbegin(); it != footer.rend(); ++it) {
            right -= it->width;
            key(right + 17, 676, it->key);
            text(right + 43, 676, 23, it->label, p.text);
        }
        if (current.controls == Controls::Locked)
            text(640, 676, 23, "Do not turn off the console", p.amber, NVG_ALIGN_CENTER);
        if (current.controls == Controls::ConfirmDesktop)
            text(72, 676, 23, "Confirm in NXKit on your computer", p.text);
    }

    void choices() {
        bool home = current.controls == Controls::Home;
        const int top = listTop(), height = rowHeight();
        text(186, top - 94, 38, current.title, p.text);
        text(186, top - 46, 23, current.detail, p.secondary);
        if (rowCount() > pageSize) {
            text(906, top - 94, 33, "\ue5cb", p.accent, NVG_ALIGN_CENTER, 0, true);
            text(980, top - 94, 22,
                 std::to_string(firstRow() / pageSize + 1) + " / " +
                     std::to_string((rowCount() + pageSize - 1) / pageSize),
                 p.secondary, NVG_ALIGN_CENTER);
            text(1054, top - 94, 33, "\ue5cc", p.accent, NVG_ALIGN_CENTER, 0, true);
        }
        constexpr const char* names[]{"Find on Wi-Fi", "Connect via USB", "Enter address", "Inject RCM payload"};
        constexpr const char* symbols[]{"\ue63e", "\ue1e0", "\ue312", "\ue24d"};
        const int end = std::min(firstRow() + pageSize, rowCount());
        for (int i = firstRow(); i <= end; i++)
            rect(186, top + (i - firstRow()) * height, 908, 1, p.line);
        for (int i = firstRow(); i < end; i++) {
            const int y = top + (i - firstRow()) * height;
            const bool active = i == selected;
            if (active) {
                rect(182, y - 4, 916, height + 8, p.focus, 5);
                rect(186, y, 908, height, p.selection, 2);
            }
            const auto c = active ? p.accent : p.secondary;
            const int center = y + height / 2;
            const bool file = current.controls == Controls::Payloads;
            const char* symbol = home ? symbols[i] : file ? "\ue24d" : "\ue30a";
            text(231, center, 36, symbol, c, NVG_ALIGN_CENTER, 0, true);
            if (home) {
                text(273, center, 27, names[i], p.text);
                if (i == 1 || i == 2) key(1054, center, i == 1 ? "Y" : "X");
                continue;
            }
            if (file) {
                text(273, center - 14, 26, current.payloads[i].name, p.text, NVG_ALIGN_LEFT, 800,
                     false, true);
                text(273, center + 17, 19, current.payloads[i].path.substr(5), c, NVG_ALIGN_LEFT, 800,
                     false, true);
            } else {
                constexpr int left = 273, right = 1066, gap = 28, detailWidth = 210;
                text(left, center, 27, current.computers[i].name, p.text, NVG_ALIGN_LEFT,
                     right - left - gap - detailWidth, false, true);
                text(right, center, 22, current.computers[i].address, c, NVG_ALIGN_RIGHT,
                     detailWidth, false, true);
            }
        }
        if (home) paragraph(594, 20, current.diagnostic, tone(), 2);
    }

    void transfer() {
        auto& t = current.transfer;
        text(186, 139, 22, current.title, current.tone == Tone::Normal ? p.accent : tone());
        text(186, 188, 36, t.name, p.text, NVG_ALIGN_LEFT, 908, false, true);
        if (t.fraction < 0)
            paragraph(235, 21, current.detail, p.text, 3);
        else
            text(186, 232, 24, current.detail, tone(), NVG_ALIGN_LEFT, 908);
        if (t.fraction >= 0) text(186, 266, 19, t.item, p.secondary, NVG_ALIGN_LEFT, 908);
        if (t.fraction >= 0) {
            text(186, 310, 30, std::to_string(int(t.fraction * 100)) + "%  ·  " + t.progressLabel, p.text);
            text(1094, 310, 23, t.eta, p.text, NVG_ALIGN_RIGHT);
            rect(186, 340, 908, 11, p.line, 5);
            if (t.fraction > 0) rect(186, 340, 908 * t.fraction, 11, p.accent, 5);
        }
        int y = t.fraction >= 0 ? 379 : 325;
        for (size_t i = 0; i < t.stats.size(); ++i) {
            int x = 186 + int(i % 2) * 482;
            rect(x, y, 426, 1, p.line);
            text(x, y + 23, 21, t.stats[i].first, p.secondary);
            text(x + 426, y + 23, 21, t.stats[i].second, p.text, NVG_ALIGN_RIGHT, 260);
            if (i % 2) y += 48;
        }
        if (t.stats.size() % 2) y += 48;
        if (!current.diagnostic.empty())
            paragraph(y + 14, 17, current.diagnostic, p.secondary, std::clamp((627 - y) / 24, 0, 10));
    }

    void status() {
        const char* symbol = current.tone == Tone::Success  ? "\ue86c"
                             : current.tone == Tone::Normal ? "\ue88e"
                                                            : "\ue002";
        if (current.title == "Finding computers") symbol = "\ue63e";
        if (current.title.find("USB") == 0) symbol = "\ue1e0";
        const int y = current.diagnostic.empty() ? 346 : 243;
        text(640, y - 82, 78, symbol, current.tone == Tone::Normal ? p.accent : tone(), NVG_ALIGN_CENTER, 0, true);
        text(640, y, 38, current.title, p.text, NVG_ALIGN_CENTER, 1060);
        paragraph(y + 58, 24, current.detail, p.secondary, 4);
        if (!current.diagnostic.empty()) {
            rect(186, 423, 908, 1, p.line);
            paragraph(456, 18, current.diagnostic, p.secondary, 7);
        }
    }

  public:
    Companion() {
        setFocusable(true);
        setHideHighlight(true);
        setHideClickAnimation(true);
        auto bind = [this](ControllerButton button, Action action) {
            registerAction("", button, [action](View*) {
                for (const auto& hint : hints(current.controls))
                    if (hint.action == action || (action == Action::Select && hint.action == Action::Approve)) {
                        invoke(hint.action);
                        return true;
                    }
                if (current.controls == Controls::Home && (action == Action::USB || action == Action::Address))
                    invoke(action);
                return true;
            });
        };
        bind(BUTTON_A, Action::Select);
        bind(BUTTON_B, Action::Back);
        bind(BUTTON_START, Action::Exit);
        bind(BUTTON_Y, Action::USB);
        bind(BUTTON_X, Action::Address);
        registerAction("", BUTTON_NAV_LEFT, [](View*) { changePage(false); return true; });
        registerAction("", BUTTON_NAV_RIGHT, [](View*) { changePage(true); return true; });
        for (auto direction : {BUTTON_NAV_UP, BUTTON_NAV_DOWN}) {
            registerAction(
                "", direction,
                [direction](View*) {
                    int n = rowCount();
                    if (n) selected = (selected + n + (direction == BUTTON_NAV_DOWN ? 1 : -1)) % n;
                    return true;
                },
                true, true);
        }
#ifndef __SWITCH__
        auto shortcut = [this](BrlsKeyboardScancode code, Action action) {
            registerAction(BrlsKeyCombination(code), [action](View*) {
                if (current.controls == Controls::Home || action == Action::Next || action == Action::Previous ||
                    action == Action::Theme)
                    invoke(action);
                return true;
            });
        };
        shortcut(BRLS_KBD_KEY_X, Action::Address);
        shortcut(BRLS_KBD_KEY_Y, Action::USB);
        shortcut(BRLS_KBD_KEY_T, Action::Theme);
        shortcut(BRLS_KBD_KEY_N, Action::Next);
        shortcut(BRLS_KBD_KEY_P, Action::Previous);
#endif
        for (auto& area : areas) {
            area = new Target();
            addView(area);
        }
        targets();
    }

    void targets() {
        size_t used = 0;
        auto hit = [&](int x, int y, int w, int h, std::function<void()> fn) {
            areas[used++]->configure(offsetX + x * scale, offsetY + y * scale, w * scale, h * scale,
                                     std::move(fn));
        };
        footer = hints(current.controls);
        int x = 1224;
        for (auto it = footer.rbegin(); it != footer.rend(); ++it) {
            x -= it->width;
            hit(x, 638, it->width, 78, [action = it->action] { invoke(action); });
        }
        page = firstRow();
        for (int i = 0; i < std::min(pageSize, rowCount() - page); i++) {
            hit(186, listTop() + i * rowHeight(), 908, rowHeight(), [i] {
                selected = firstRow() + i;
                invoke(Action::Select);
            });
        }
        if (rowCount() > pageSize) {
            hit(870, 115, 72, 70, [] { changePage(false); });
            hit(1018, 115, 72, 70, [] { changePage(true); });
        }
        while (used < areas.size())
            areas[used++]->hideTarget();
    }

    void draw(NVGcontext* vg, float x, float y, float w, float h, Style style, FrameContext* ctx) override {
        this->vg = vg;
        p = Application::getThemeVariant() == ThemeVariant::DARK ? dark : light;
        rect(x, y, w, h, p.background);
        const float fit = std::min(w / 1280.f, h / 720.f);
        const float left = (w - 1280 * fit) / 2, top = (h - 720 * fit) / 2;
        if (fit != scale || left != offsetX || top != offsetY || page != firstRow()) {
            scale = fit;
            offsetX = left;
            offsetY = top;
            targets();
        }
        nvgSave(vg);
        nvgTranslate(vg, offsetX, offsetY);
        nvgScale(vg, scale, scale);
        chrome();
        if (confirmCancel) {
            text(640, 314, 38, "Cancel this transfer?", p.text, NVG_ALIGN_CENTER);
            paragraph(374, 24, current.transfer.name.empty() ? current.title : current.transfer.name, p.secondary,
                      3);
        } else if (rowCount())
            choices();
        else if (!current.transfer.name.empty())
            transfer();
        else
            status();
        nvgRestore(vg);
        Box::draw(vg, x, y, w, h, style, ctx);
    }
};
Companion* view = nullptr;
void refreshTargets() {
    view->targets();
}
} // namespace

Screen home(const std::string& notice, Tone tone) {
    return {"NXKit Companion", "Connect to NXKit or inject a payload into a Switch in RCM.", Controls::Home, tone,
            notice};
}
Screen picker(const std::vector<nxkit::Computer>& computers) {
    Screen s("Choose a computer", "Computers waiting for a connection on your network", Controls::Computers);
    s.computers = computers;
    return s;
}
Screen payloadPicker(const std::vector<PayloadOption>& payloads) {
    Screen s("Choose a payload", "From this Switch's SD card", Controls::Payloads);
    s.payloads = payloads;
    return s;
}
bool start(Handler fn) {
    handler = std::move(fn);
    if (!Application::init()) return false;
    Application::createWindow("NXKit Companion");
    icon = nvgCreateImage(Application::getNVGContext(), BRLS_ASSET("nxkit.png"), 0);
    Application::setGlobalQuit(false);
    view = new Companion();
    Application::pushActivity(new Activity(view));
    return true;
}
void show(Screen next) {
    bool changed = current.controls != next.controls || current.computers.size() != next.computers.size() ||
                   current.payloads.size() != next.payloads.size();
    current = std::move(next);
    if (changed) {
        confirmCancel = false;
        selected = 0;
        view->targets();
    }
}
void battery(Battery value) {
    power = value;
}
bool frame() {
    return Application::mainLoop();
}
void quit() {
    Application::quit();
}
void setLight(bool value) {
    Application::getPlatform()->setThemeVariant(value ? ThemeVariant::LIGHT : ThemeVariant::DARK);
}
} // namespace ui
