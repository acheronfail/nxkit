#pragma once

#include <algorithm>
#include <cstddef>
#include <cstdint>
#include <map>
#include <optional>
#include <tuple>
#include <utility>
#include <vector>

namespace dbi::install {

struct MetaKey {
    uint64_t id;
    uint32_t version;
    uint8_t type;

    bool operator<(const MetaKey& other) const {
        return std::tie(id, version, type) < std::tie(other.id, other.version, other.type);
    }
};
using MetaBytes = std::vector<uint8_t>;
using MetaSnapshot = std::optional<MetaBytes>;

// Store contract: a missing key is a successful read with a disengaged value.
// NCM mutates its in-memory database at Set; closing the handle is not an undo.
class MetaTransaction {
public:
    struct Record {
        MetaKey key;
        MetaBytes bytes;
    };

    bool stage(MetaKey key, const uint8_t* data, size_t size) {
        if (!data || !size || size > maxValueSize) return false;
        const auto found = index_.find(key);
        if (found != index_.end()) {
            const auto& bytes = records_[found->second].bytes;
            return bytes.size() == size && std::equal(bytes.begin(), bytes.end(), data);
        }
        if (size > maxBatchSize - stagedBytes_) return false;
        index_.emplace(key, records_.size());
        records_.push_back({key, MetaBytes(data, data + size)});
        stagedBytes_ += size;
        return true;
    }

    const std::vector<Record>& records() const { return records_; }
    bool restored() const { return restored_; }

    void clear() {
        records_.clear();
        index_.clear();
        stagedBytes_ = 0;
        restored_ = true;
    }

    template <typename Store>
    bool commit(Store& store) {
        if (records_.empty() || !restored_) return false;
        std::vector<MetaSnapshot> previous(records_.size());
        size_t snapshotBytes = 0;
        for (size_t i = 0; i < records_.size(); ++i) {
            if (!store.read(records_[i].key, previous[i])) return false;
            if (!previous[i]) continue;
            if (previous[i]->size() > maxBatchSize - snapshotBytes) return false;
            snapshotBytes += previous[i]->size();
        }

        std::vector<size_t> attempted;
        for (size_t i = 0; i < records_.size(); ++i) {
            const auto& record = records_[i];
            if (previous[i] && *previous[i] == record.bytes) continue;
            // Detect an intervening change before replacing any existing key.
            MetaSnapshot current;
            if (!store.read(record.key, current) || current != previous[i]) {
                restored_ = restore(store, previous, attempted);
                return false;
            }
            attempted.push_back(i);
            if (!store.write(record.key, record.bytes)) {
                restored_ = restore(store, previous, attempted);
                return false;
            }
        }
        if (attempted.empty() || store.flush()) return true;
        restored_ = restore(store, previous, attempted);
        return false;
    }

    static constexpr size_t maxValueSize = 16 * 1024 * 1024;
    static constexpr size_t maxBatchSize = 32 * 1024 * 1024;

private:
    template <typename Store>
    bool restore(Store& store, const std::vector<MetaSnapshot>& previous,
                 const std::vector<size_t>& attempted) {
        bool success = true;
        for (auto it = attempted.rbegin(); it != attempted.rend(); ++it) {
            const size_t i = *it;
            const auto& record = records_[i];
            MetaSnapshot current;
            if (!store.read(record.key, current)) { success = false; continue; }
            if (current == previous[i]) continue;
            // Preserve a value that this transaction did not write.
            if (!current || *current != record.bytes) { success = false; continue; }
            if (previous[i]) {
                if (!store.write(record.key, *previous[i])) success = false;
            } else if (!store.remove(record.key)) {
                success = false;
            }
        }
        if (!attempted.empty() && !store.flush()) success = false;
        return success;
    }

    std::vector<Record> records_;
    std::map<MetaKey, size_t> index_;
    size_t stagedBytes_ = 0;
    bool restored_ = true;
};

} // namespace dbi::install
