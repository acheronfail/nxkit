// NCZ (solid and NCZBLOCK) layout: https://github.com/nicoboss/nsz/blob/master/docs/formats.md#ncz
#include "ncz.h"
#include <algorithm>
#include <cstring>
#include <memory>
#include <vector>
#include <zstd.h>

extern "C" {
#include <switch/crypto/aes_ctr.h>
}

namespace dbi::crypto {
namespace {

using Clock = std::chrono::steady_clock;

constexpr size_t NcaHeaderSize = 0x4000;
constexpr size_t SectionRecordSize = 0x40;
constexpr uint64_t MaxNcaSize = (uint64_t{1} << 48) - 1;
constexpr size_t IoChunk = 0x100000;

uint64_t readLe(const uint8_t* p, size_t n) {
    uint64_t result = 0;
    while (n) result = (result << 8) | p[--n];
    return result;
}

// Reads are relative to the NCZ entry, never to neighboring package members.
struct Entry {
    io::ContentSource& src;
    uint64_t start, size;

    bool valid() const {
        const auto available = src.size();
        return start <= available && size <= available - start;
    }

    bool read(uint64_t offset, void* dst, size_t len, bool payload = false) const {
        if (offset > size || len > size - offset) return false;
        auto* p = static_cast<uint8_t*>(dst);
        while (len) {
            const size_t got = payload ? src.readSequential(p, start + offset, len, start + size)
                                       : src.read(p, start + offset, len);
            if (!got || got > len) return false;
            offset += got;
            p += got;
            len -= got;
        }
        return true;
    }
};

struct Section {
    uint64_t start, end;
    bool ctr;
    uint8_t key[16], counter[16];
};

struct Layout {
    std::vector<Section> sections;
    uint64_t ncaSize = 0;
    uint64_t dataOffset = 0;
    uint64_t blockTable = 0;
    uint64_t blockSize = 0;  // 0 for a solid stream
    uint32_t blockCount = 0;
};

bool readLayout(const Entry& entry, Layout& layout) {
    uint8_t header[24];
    if (!entry.valid() || !entry.read(NcaHeaderSize, header, 16) || std::memcmp(header, "NCZSECTN", 8)) return false;
    const uint64_t sectionCount = readLe(header + 8, 8);
    const uint64_t sectionTable = NcaHeaderSize + 16;
    if (!sectionCount || sectionCount > 65536 || sectionCount > (entry.size - sectionTable) / SectionRecordSize) return false;
    layout.sections.reserve(sectionCount);

    // Read a page at a time, including over remote ContentSources.
    uint8_t records[4096];
    uint64_t previousEnd = 0;
    for (uint64_t i = 0; i < sectionCount;) {
        const size_t count = std::min<uint64_t>(sectionCount - i, sizeof records / SectionRecordSize);
        if (!entry.read(sectionTable + i * SectionRecordSize, records, count * SectionRecordSize)) return false;
        for (size_t j = 0; j < count; ++j) {
            const uint8_t* p = records + j * SectionRecordSize;
            const uint64_t off = readLe(p, 8), len = readLe(p + 8, 8), type = readLe(p + 0x10, 8);
            if (off < previousEnd || off > MaxNcaSize || len > MaxNcaSize - off) return false;
            if (!len) {
                if (off != previousEnd) return false;
                continue;
            }
            if (type != 0 && type != 1 && type != 3 && type != 4) return false;
            Section s{off, off + len, type == 3 || type == 4, {}, {}};
            std::memcpy(s.key, p + 0x20, sizeof s.key);
            std::memcpy(s.counter, p + 0x30, sizeof s.counter);
            layout.sections.push_back(s);
            previousEnd = s.end;
        }
        i += count;
    }

    layout.ncaSize = previousEnd;
    if (layout.ncaSize <= NcaHeaderSize) return false;
    layout.dataOffset = sectionTable + sectionCount * SectionRecordSize;
    if (!entry.read(layout.dataOffset, header, 8)) return false;
    if (std::memcmp(header, "NCZBLOCK", 8)) {
        return readLe(header, 4) == ZSTD_MAGICNUMBER;
    }

    if (!entry.read(layout.dataOffset, header, sizeof header)) return false;
    const uint8_t exponent = header[11];
    if (header[8] != 2 || header[9] != 1 || exponent < 14 || exponent > 32) return false;
    const uint64_t bodySize = layout.ncaSize - NcaHeaderSize;
    layout.blockCount = static_cast<uint32_t>(readLe(header + 0xC, 4));
    layout.blockSize = uint64_t{1} << exponent;
    if (readLe(header + 0x10, 8) != bodySize ||
        layout.blockCount != 1 + (bodySize - 1) / layout.blockSize) return false;
    layout.blockTable = layout.dataOffset + sizeof header;
    const uint64_t tableSize = uint64_t{layout.blockCount} * 4;
    if (tableSize >= entry.size - layout.blockTable ||
        layout.blockCount > entry.size - layout.blockTable - tableSize) return false;
    layout.dataOffset = layout.blockTable + tableSize;
    return true;
}

void applyCtr(const Section& section, uint64_t off, uint8_t* bytes, size_t size) {
    uint8_t counter[16];
    std::memcpy(counter, section.counter, 8);
    const uint64_t block = off >> 4;
    for (size_t i = 0; i < 8; ++i) counter[15 - i] = static_cast<uint8_t>(block >> (8 * i));
    Aes128CtrContext ctr;
    aes128CtrContextCreate(&ctr, section.key, counter);

    // libnx retains the unused keystream from a partial block in the context.
    const size_t skip = off & 15;
    if (skip) {
        uint8_t discard[16]{};
        aes128CtrCrypt(&ctr, discard, discard, skip);
    }
    aes128CtrCrypt(&ctr, bytes, bytes, size);
}

class BodyWriter {
public:
    BodyWriter(const Layout& layout, NcaWriteSink& sink, NczTimings& timings)
        : layout_(layout), sink_(sink), timings_(timings) {}

    bool write(uint8_t* bytes, size_t size) {
        if (size > remaining()) return false;
        while (size) {
            while (current_ < layout_.sections.size() && layout_.sections[current_].end <= out_) ++current_;
            if (current_ == layout_.sections.size()) return false;
            const Section& s = layout_.sections[current_];
            // Bytes between the verbatim header and the first section (and any
            // explicit gaps) come from the decompressed stream, not zero fill.
            const bool inSection = out_ >= s.start;
            const auto end = inSection ? s.end : s.start;
            const size_t run = std::min<uint64_t>(size, end - out_);
            if (inSection && s.ctr) {
                const auto started = Clock::now();
                applyCtr(s, out_, bytes, run);
                timings_.reencrypt += Clock::now() - started;
            }
            if (!sink_.write(out_, bytes, run)) return false;
            out_ += run;
            bytes += run;
            size -= run;
        }
        return true;
    }

    uint64_t remaining() const { return layout_.ncaSize - out_; }

private:
    const Layout& layout_;
    NcaWriteSink& sink_;
    NczTimings& timings_;
    uint64_t out_ = NcaHeaderSize;
    size_t current_ = 0;
};

class Decompressor {
public:
    explicit Decompressor(NczTimings& timings)
        : z_(ZSTD_createDStream(), ZSTD_freeDStream), input_(IoChunk), output_(IoChunk),
          timings_(timings) {}

    bool valid() const {
        // Cap decoder-side allocations independently of an untrusted frame.
        return z_ && !ZSTD_isError(ZSTD_DCtx_setParameter(z_.get(), ZSTD_d_windowLogMax, 27));
    }

    bool copy(const Entry& entry, uint64_t offset, uint64_t size, BodyWriter& writer) {
        while (size) {
            const size_t n = std::min<uint64_t>(input_.size(), size);
            if (!entry.read(offset, input_.data(), n, true) || !writer.write(input_.data(), n)) return false;
            offset += n;
            size -= n;
        }
        return true;
    }

    bool expand(const Entry& entry, uint64_t offset, uint64_t compressed, uint64_t expected, bool singleFrame,
                BodyWriter& writer) {
        auto started = Clock::now();
        const size_t initStatus = ZSTD_initDStream(z_.get());
        timings_.decompress += Clock::now() - started;
        if (ZSTD_isError(initStatus)) return false;
        ZSTD_inBuffer in{input_.data(), 0, 0};
        for (;;) {
            if (in.pos == in.size && compressed) {
                const size_t n = std::min<uint64_t>(input_.size(), compressed);
                if (!entry.read(offset, input_.data(), n, true)) return false;
                in = {input_.data(), n, 0};
                offset += n;
                compressed -= n;
            }
            ZSTD_outBuffer out{output_.data(), output_.size(), 0};
            const size_t consumedBefore = in.pos;
            started = Clock::now();
            const size_t status = ZSTD_decompressStream(z_.get(), &out, &in);
            timings_.decompress += Clock::now() - started;
            if (ZSTD_isError(status) || out.pos > expected || !writer.write(output_.data(), out.pos)) return false;
            expected -= out.pos;
            if (!status) {
                if (!compressed && in.pos == in.size) return expected == 0;
                if (singleFrame) return false;
            }
            if (in.pos == consumedBefore && !out.pos) return false;
        }
    }

private:
    std::unique_ptr<ZSTD_DStream, decltype(&ZSTD_freeDStream)> z_;
    std::vector<uint8_t> input_, output_;
    NczTimings& timings_;
};

bool expandBlocks(const Entry& entry, const Layout& layout, Decompressor& z, BodyWriter& writer) {
    uint64_t offset = layout.dataOffset;
    uint8_t tablePage[4096];
    for (uint32_t i = 0; i < layout.blockCount;) {
        const uint32_t count = std::min<uint64_t>(layout.blockCount - i, sizeof tablePage / 4);
        if (!entry.read(layout.blockTable + uint64_t{i} * 4, tablePage, count * 4)) return false;
        for (uint32_t j = 0; j < count; ++j) {
            const uint64_t stored = readLe(tablePage + j * 4, 4);
            const uint64_t plain = std::min(layout.blockSize, writer.remaining());
            if (!stored || stored > plain || stored > entry.size - offset) return false;
            const bool ok = stored == plain ? z.copy(entry, offset, stored, writer)
                                            : z.expand(entry, offset, stored, plain, true, writer);
            if (!ok) return false;
            offset += stored;
        }
        i += count;
    }
    return !writer.remaining() && offset == entry.size;
}

} // namespace

uint64_t nczReconstructedSize(io::ContentSource& src, uint64_t nczStart, uint64_t nczLen) {
    Layout layout;
    return readLayout({src, nczStart, nczLen}, layout) ? layout.ncaSize : 0;
}

bool nczReconstruct(io::ContentSource& src, uint64_t nczStart, uint64_t nczLen, NcaWriteSink& sink,
                    NczTimings& timings) {
    const Entry entry{src, nczStart, nczLen};
    Layout layout;
    if (!readLayout(entry, layout)) return false;
    std::vector<uint8_t> header(NcaHeaderSize);
    if (!entry.read(0, header.data(), header.size()) || !sink.write(0, header.data(), header.size())) return false;
    BodyWriter writer(layout, sink, timings);
    Decompressor z(timings);
    if (!z.valid()) return false;
    if (layout.blockSize) return expandBlocks(entry, layout, z, writer);
    return z.expand(entry, layout.dataOffset, nczLen - layout.dataOffset, writer.remaining(), false, writer) &&
           !writer.remaining();
}

} // namespace dbi::crypto
