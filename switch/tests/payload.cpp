#include "payload_catalog.h"
#include "rcm_payload.h"

#include <cassert>
#include <cstdio>
#include <cstdlib>
#include <fstream>
#include <vector>
#include <sys/stat.h>
#include <unistd.h>

int main() {
    const char* scratch = std::getenv("TMPDIR");
    std::string pattern = std::string(scratch && *scratch ? scratch : "/tmp") + "/nxkit-payload-XXXXXX";
    std::vector<char> directory(pattern.begin(), pattern.end());
    directory.push_back('\0');
    const char* root = mkdtemp(directory.data());
    assert(root);
    const std::string base(root);
    assert(mkdir((base + "/atmosphere").c_str(), 0700) == 0);
    assert(mkdir((base + "/bootloader").c_str(), 0700) == 0);
    assert(mkdir((base + "/bootloader/payloads").c_str(), 0700) == 0);
    auto put = [](const std::string& path) { std::ofstream(path, std::ios::binary).put('x'); };
    put(base + "/atmosphere/reboot_payload.bin");
    put(base + "/bootloader/payloads/z.bin");
    put(base + "/bootloader/payloads/a.BIN");
    put(base + "/bootloader/payloads/ignored.txt");
    auto files = nxkit::listPayloadFiles(base);
    assert(files.size() == 3);
    assert(files[0].name == "reboot_payload.bin");
    assert(files[1].name == "a.BIN");
    assert(files[2].name == "z.bin");
    const auto image = nxkit::makeRcmImage({0xaa, 0xbb});
    assert(image.size() % 0x1000 == 0);
    assert(image[0] == 0x98 && image[1] == 0x02 && image[2] == 0x03);
    assert(image[0x2a8] == 0 && image[0x2a9] == 0xf0);
    assert(image[0x102a8] == 0xaa && image[0x102a9] == 0xbb);
    std::remove((base + "/atmosphere/reboot_payload.bin").c_str());
    std::remove((base + "/bootloader/payloads/z.bin").c_str());
    std::remove((base + "/bootloader/payloads/a.BIN").c_str());
    std::remove((base + "/bootloader/payloads/ignored.txt").c_str());
    rmdir((base + "/bootloader/payloads").c_str());
    rmdir((base + "/bootloader").c_str());
    rmdir((base + "/atmosphere").c_str());
    rmdir(base.c_str());
}
