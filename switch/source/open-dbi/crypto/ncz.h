// ncz.h - reconstruct an original NCA from a compressed .ncz (NSZ/XCZ).
//
// CLEAN-ROOM from the public NCZ format (the `nsz` tool): the .ncz is the first
// 0x4000 of the NCA verbatim, then an "NCZSECTN" section table, then the body as
// a solid zstd stream or as compressed/raw blocks described by "NCZBLOCK".
// The section table supplies the CTR parameters to reconstruct the original
// encrypted bytes. This is not content authentication.
#pragma once
#include <chrono>
#include <cstdint>
#include <cstddef>
#include "../io/content_source.h"

namespace dbi::crypto {

// Receives reconstructed NCA bytes at their NCA offset (sequential, ascending).
struct NcaWriteSink {
    virtual ~NcaWriteSink() = default;
    virtual bool write(uint64_t ncaOffset, const void* data, size_t len) = 0;
};

// Reconstructed size from the NCZ headers in this entry. 0 on malformed headers.
uint64_t nczReconstructedSize(io::ContentSource& src, uint64_t nczStart, uint64_t nczLen);

struct NczTimings {
    std::chrono::steady_clock::duration decompress{};
    std::chrono::steady_clock::duration reencrypt{};
};

// Reconstruct the NCA from the .ncz at [nczStart, nczStart+nczLen) into `sink`.
// True means the entire entry was consumed and all NCA bytes were written in
// order, without gaps. On error the sink might have received a prefix.
bool nczReconstruct(io::ContentSource& src, uint64_t nczStart, uint64_t nczLen, NcaWriteSink& sink,
                    NczTimings& timings);

} // namespace dbi::crypto
