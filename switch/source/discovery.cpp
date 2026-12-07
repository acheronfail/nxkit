#include "discovery.h"

#include <arpa/inet.h>
#include <netinet/in.h>
#include <poll.h>
#include <sys/socket.h>
#include <unistd.h>

#include <algorithm>
#include <array>
#include <chrono>

namespace nxkit {
namespace {

using Clock = std::chrono::steady_clock;

constexpr uint16_t mdnsPort = 5353;
constexpr uint16_t typeA = 1, typePTR = 12, typeTXT = 16, typeSRV = 33;
constexpr std::string_view serviceName = "_nxkit._tcp.local.";
constexpr size_t maxComputers = 12;

struct Record {
    std::string name;
    uint16_t type;
    size_t start;
    size_t end;
};

uint16_t word(std::string_view packet, size_t offset) {
    return (static_cast<unsigned char>(packet[offset]) << 8) |
           static_cast<unsigned char>(packet[offset + 1]);
}

bool readName(std::string_view packet, size_t& offset, std::string& name) {
    name.clear();
    size_t pos = offset;
    bool jumped = false;
    unsigned pointers = 0;
    while (pos < packet.size()) {
        const size_t labelStart = pos;
        size_t size = static_cast<unsigned char>(packet[pos++]);
        if ((size & 0xc0) == 0xc0) {
            if (pos == packet.size() || ++pointers > 16) return false;
            const size_t target = ((size & 0x3f) << 8) | static_cast<unsigned char>(packet[pos++]);
            if (target < 12 || target >= labelStart) return false;
            if (!jumped) offset = pos;
            jumped = true;
            pos = target;
            continue;
        }
        if (size == 0) {
            if (!jumped) offset = pos;
            return true;
        }
        if (size > 63 || name.size() + size + 1 > 254 || size > packet.size() - pos) return false;
        while (size--) {
            auto c = static_cast<unsigned char>(packet[pos++]);
            if (c <= ' ' || c >= 0x7f || c == '.') return false;
            name += c >= 'A' && c <= 'Z' ? static_cast<char>(c + ('a' - 'A')) : static_cast<char>(c);
        }
        name += '.';
    }
    return false;
}

std::vector<Record> responseRecords(std::string_view packet, uint16_t id) {
    constexpr uint16_t response = 1 << 15;
    constexpr uint16_t opcode = 0xf << 11;
    constexpr uint16_t truncated = 1 << 9;
    constexpr uint16_t error = 0xf;
    if (packet.size() < 12 || word(packet, 0) != id ||
        (word(packet, 2) & (response | opcode | truncated | error)) != response) return {};
    std::vector<Record> records;
    const auto questions = word(packet, 4);
    const unsigned count = word(packet, 6) + word(packet, 8) + word(packet, 10);
    if (questions > 16 || count > 64) return {};
    size_t pos = 12;
    std::string name;
    for (unsigned i = 0; i < questions; ++i) {
        if (!readName(packet, pos, name) || packet.size() - pos < 4) return {};
        pos += 4;
    }
    for (unsigned i = 0; i < count; ++i) {
        if (!readName(packet, pos, name) || packet.size() - pos < 10) return {};
        const auto type = word(packet, pos), klass = word(packet, pos + 2), size = word(packet, pos + 8);
        pos += 10;
        if (size > packet.size() - pos) return {};
        if ((klass & 0x7fff) == 1) records.push_back({name, type, pos, pos + size});
        pos += size;
    }
    return records;
}

std::string ipv4Address(std::string_view packet, const std::vector<Record>& records, std::string_view host) {
    for (const auto& record : records) {
        if (record.type != typeA || record.name != host || record.end - record.start != 4) continue;
        const auto first = static_cast<unsigned char>(packet[record.start]);
        if (first == 0 || first == 127 || first >= 224) continue;
        char address[INET_ADDRSTRLEN];
        if (inet_ntop(AF_INET, packet.data() + record.start, address, sizeof address)) return address;
    }
    return {};
}

bool readServiceTXT(std::string_view fields, std::string& name) {
    bool supported = false;
    while (!fields.empty()) {
        size_t size = static_cast<unsigned char>(fields.front());
        fields.remove_prefix(1);
        if (size > fields.size()) return false;
        auto field = fields.substr(0, size);
        if (field == "version=1") supported = true;
        if (field.substr(0, 5) == "host=" && validHostname(field.substr(5))) name = field.substr(5);
        fields.remove_prefix(size);
    }
    return supported;
}

void addComputers(std::string_view packet, const std::vector<Record>& records, std::vector<Computer>& computers) {
    for (const auto& entry : records) {
        if (entry.type != typePTR || entry.name != serviceName || computers.size() == maxComputers) continue;
        size_t ptrOffset = entry.start;
        std::string instance;
        if (!readName(packet, ptrOffset, instance) || ptrOffset != entry.end) continue;
        const auto srv = std::find_if(records.begin(), records.end(), [&](const Record& item) {
            return item.name == instance && item.type == typeSRV && item.end - item.start >= 7;
        });
        const auto txt = std::find_if(records.begin(), records.end(), [&](const Record& item) {
            return item.name == instance && item.type == typeTXT;
        });
        if (srv == records.end() || txt == records.end()) continue;
        std::string name;
        if (!readServiceTXT(packet.substr(txt->start, txt->end - txt->start), name)) continue;
        auto port = word(packet, srv->start + 4);
        size_t hostOffset = srv->start + 6;
        std::string host;
        if (!port || !readName(packet, hostOffset, host) || hostOffset != srv->end) continue;
        auto address = ipv4Address(packet, records, host);
        if (address.empty()) continue;
        const auto duplicate = std::any_of(computers.begin(), computers.end(), [&](const Computer& item) {
            return item.address == address && item.port == port;
        });
        if (!duplicate) computers.push_back({name.empty() ? host : name, address, port});
    }
}

std::vector<uint8_t> queryPacket(std::string_view name, uint16_t type, uint16_t id) {
    std::vector<uint8_t> packet(12, 0);
    packet[0] = id >> 8;
    packet[1] = id & 255;
    packet[5] = 1;
    while (!name.empty()) {
        auto dot = name.find('.');
        auto label = name.substr(0, dot);
        packet.push_back(static_cast<uint8_t>(label.size()));
        packet.insert(packet.end(), label.begin(), label.end());
        if (dot == std::string_view::npos) break;
        name.remove_prefix(dot + 1);
    }
    packet.insert(packet.end(), {0, static_cast<uint8_t>(type >> 8),
                                 static_cast<uint8_t>(type & 255), 0, 1});
    return packet;
}

template<class OnReply>
void query(std::string_view name, uint16_t type, OnReply onReply) {
    const auto id = static_cast<uint16_t>(Clock::now().time_since_epoch().count());
    const auto request = queryPacket(name, type, id);
    // An ephemeral source port requests a unicast reply from the mDNS responder.
    const int fd = socket(AF_INET, SOCK_DGRAM, IPPROTO_UDP);
    if (fd < 0) return;

    sockaddr_in multicast{};
    multicast.sin_family = AF_INET;
    multicast.sin_port = htons(mdnsPort);
    inet_pton(AF_INET, "224.0.0.251", &multicast.sin_addr);
    bool done = false;
    for (int attempt = 0; attempt < 2 && !done; ++attempt) {
        if (sendto(fd, request.data(), request.size(), 0,
                   reinterpret_cast<sockaddr*>(&multicast), sizeof multicast) < 0) break;
        const auto deadline = Clock::now() + std::chrono::milliseconds(650);
        while (!done && Clock::now() < deadline) {
            auto remaining = std::chrono::duration_cast<std::chrono::milliseconds>(deadline - Clock::now()).count();
            pollfd pollSocket{fd, POLLIN, 0};
            if (poll(&pollSocket, 1, static_cast<int>(std::max<int64_t>(1, remaining))) <= 0 ||
                (pollSocket.revents & POLLIN) == 0) break;

            std::array<char, 1500> buffer{};
            sockaddr_in sender{};
            socklen_t senderSize = sizeof sender;
            const auto size = recvfrom(fd, buffer.data(), buffer.size(), 0,
                                       reinterpret_cast<sockaddr*>(&sender), &senderSize);
            if (size <= 0 || sender.sin_family != AF_INET || ntohs(sender.sin_port) != mdnsPort) continue;
            const std::string_view packet(buffer.data(), size);
            auto records = responseRecords(packet, id);
            if (!records.empty()) done = onReply(packet, records);
        }
    }
    close(fd);
}

}

bool validHostname(std::string_view host) {
    if (host.empty() || host.size() > 253) return false;
    if (host.back() == '.') host.remove_suffix(1);
    if (host.empty() || host.back() == '.') return false;
    while (!host.empty()) {
        const auto dot = host.find('.');
        const auto label = host.substr(0, dot);
        if (label.empty() || label.size() > 63 || label.front() == '-' || label.back() == '-') return false;
        for (char c : label) {
            if (!(c >= 'a' && c <= 'z') && !(c >= 'A' && c <= 'Z') && !(c >= '0' && c <= '9') && c != '-')
                return false;
        }
        if (dot == std::string_view::npos) break;
        host.remove_prefix(dot + 1);
    }
    return true;
}

std::vector<Computer> findComputers() {
    std::vector<Computer> computers;
    query(serviceName, typePTR, [&](std::string_view packet, const auto& records) {
        addComputers(packet, records, computers);
        return computers.size() == maxComputers;
    });
    return computers;
}

std::string resolveLocalName(std::string host) {
    if (!validHostname(host)) return {};
    std::transform(host.begin(), host.end(), host.begin(), [](char c) {
        return c >= 'A' && c <= 'Z' ? c + ('a' - 'A') : c;
    });
    if (host.back() != '.') host += '.';
    std::string address;
    query(host, typeA, [&](std::string_view packet, const auto& records) {
        address = ipv4Address(packet, records, host);
        return !address.empty();
    });
    return address;
}

}
