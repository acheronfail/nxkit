#include "ui.h"
#include <borealis.hpp>
#include <cassert>
#include <optional>

using namespace brls;

int main() {
    std::optional<ui::Action> action;
    size_t index = 0;
    if (!ui::start([&](ui::Action a, size_t row) {
            action = a;
            index = row;
        }))
        return 1;
    auto tick = [] {
        for (int i = 0; i < 3; ++i)
            if (!ui::frame()) std::abort();
    };
    do {
        tick();
    } while (Application::isInputBlocks());
    auto button = [](ControllerButton b) { Application::onControllerButtonPressed(b, false); };
    auto expect = [&](ui::Action expected) {
        assert(action == expected);
        action.reset();
    };
    button(BUTTON_A);
    expect(ui::Action::Wifi);
    button(BUTTON_NAV_DOWN);
    button(BUTTON_A);
    expect(ui::Action::USB);
    button(BUTTON_X);
    expect(ui::Action::Address);
    Application::onKeyboardPressed(BrlsKeyCombination(BRLS_KBD_KEY_Y), false);
    expect(ui::Action::USB);
    button(BUTTON_NAV_DOWN);
    button(BUTTON_NAV_DOWN);
    button(BUTTON_A);
    expect(ui::Action::Payloads);

    constexpr float wifiY = 278; // Center of the first row in the four-item home menu.
    TouchState touch;
    touch.position = {300, wifiY};
    auto* target = Application::getCurrentFocus()->hitTest(touch.position);
    assert(target);
    auto gesture = [&](TouchPhase phase, float y) {
        touch.phase = phase;
        touch.position.y = y;
        target->gestureRecognizerRequest(touch, {}, target);
    };
    gesture(TouchPhase::START, wifiY);
    gesture(TouchPhase::STAY, 500);
    gesture(TouchPhase::END, 500);
    assert(!action);
    gesture(TouchPhase::START, wifiY);
    gesture(TouchPhase::END, wifiY);
    expect(ui::Action::Wifi);

    ui::show(ui::payloadPicker({{"fusee.bin", "sdmc:/bootloader/payloads/fusee.bin"}}));
    button(BUTTON_A);
    expect(ui::Action::Select);
    assert(index == 0);
    button(BUTTON_B);
    expect(ui::Action::Back);

    ui::show(ui::picker(std::vector<nxkit::Computer>(12)));
    button(BUTTON_NAV_RIGHT);
    tick();
    button(BUTTON_A);
    expect(ui::Action::Select);
    assert(index == 5);
    button(BUTTON_NAV_LEFT);
    button(BUTTON_NAV_UP);
    tick();
    button(BUTTON_A);
    expect(ui::Action::Select);
    assert(index == 11);
    button(BUTTON_NAV_DOWN);
    button(BUTTON_A);
    expect(ui::Action::Select);
    assert(index == 0);
    ui::show({"Saving", "", ui::Controls::Cancel});
    button(BUTTON_B);
    assert(!action);
    button(BUTTON_B);
    assert(!action);
    button(BUTTON_B);
    ui::show({"Saving", "Updated", ui::Controls::Cancel});
    button(BUTTON_A);
    expect(ui::Action::Back);
    ui::show({"Finishing", "", ui::Controls::Locked});
    button(BUTTON_B);
    button(BUTTON_A);
    assert(!action);
    ui::show({"Firmware", "", ui::Controls::ConfirmDesktop});
    button(BUTTON_A);
    assert(!action);
    ui::show({"Firmware", "", ui::Controls::Firmware});
    button(BUTTON_A);
    expect(ui::Action::Approve);
    ui::quit();
    while (ui::frame()) {
    }
}
