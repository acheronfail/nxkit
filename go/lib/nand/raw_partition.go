package nand

import (
	"bytes"
	"errors"
	"fmt"
	"io"

	"github.com/acheronfail/nxkit/lib/fat/backend"
	"github.com/diskfs/go-diskfs/partition/gpt"
)

// RestoreRawPartition replaces an entire GPT partition and verifies the write. The
// original bytes are used to detect changes since preparation and to roll back a failed write.
func RestoreRawPartition(dump backend.Storage, part *gpt.Partition, original, replacement []byte) error {
	writable, err := dump.Writable()
	if err != nil {
		return err
	}
	region, err := OpenRawPartition(dump, part)
	if err != nil {
		return err
	}
	if int64(len(original)) != region.Size() || len(replacement) != len(original) {
		return fmt.Errorf("restore data must match the partition size of %d bytes", region.Size())
	}
	table, err := gpt.Read(dump, int(SectorSize), int(SectorSize))
	if err != nil {
		return fmt.Errorf("read the current partition table: %w", err)
	}
	// The standard Switch GPT uses sectors 0–33 for its primary table and header.
	if part.Start < 34 || part.End > table.LastDataSector() {
		return fmt.Errorf("partition overlaps the area reserved for the GPT")
	}
	found := false
	for _, entry := range table.Partitions {
		if entry == nil {
			continue
		}
		if entry.Index == part.Index && entry.Type == part.Type && entry.Start == part.Start && entry.End == part.End {
			found = true
			continue
		}
		if entry.Start <= part.End && entry.End >= part.Start {
			return fmt.Errorf("partition overlaps %s in the current partition table", entry.Name)
		}
	}
	if !found {
		return fmt.Errorf("the partition changed since the dump was opened")
	}

	verify := make([]byte, len(original))
	if err := checkPartitionBytes(region, verify, original); err != nil {
		return fmt.Errorf("the partition changed before restore: %w", err)
	}
	_, offset, _ := region.Outer()
	writeAndVerify := func(data []byte) error {
		n, err := writable.WriteAt(data, offset)
		if err != nil {
			return err
		}
		if n != len(data) {
			return io.ErrShortWrite
		}
		if err := syncDump(dump); err != nil {
			return err
		}
		return checkPartitionBytes(region, verify, data)
	}
	if err := writeAndVerify(replacement); err != nil {
		if rollbackErr := writeAndVerify(original); rollbackErr != nil {
			return errors.Join(fmt.Errorf("restore failed: %w", err), fmt.Errorf("rollback failed: %w", rollbackErr))
		}
		return fmt.Errorf("restore failed and the original bytes were restored: %w", err)
	}
	return nil
}

func checkPartitionBytes(region *io.SectionReader, buffer, expected []byte) error {
	if _, err := region.ReadAt(buffer, 0); err != nil {
		return err
	}
	if !bytes.Equal(buffer, expected) {
		return fmt.Errorf("partition bytes did not match")
	}
	return nil
}

func syncDump(dump backend.Storage) error {
	if split, ok := dump.(*SplitBackend); ok {
		return split.Flush()
	}
	file, err := dump.Sys()
	if err != nil {
		return err
	}
	return file.Sync()
}
