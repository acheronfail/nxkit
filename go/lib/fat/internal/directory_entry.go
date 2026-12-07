package internal

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf16"
)

// If no run fits, return the start of the free slots at the end.
func findAvailableDirectoryEntry(dirBytes []byte, numEntries int) (int, bool) {
	count := 0
	for i := 0; i < len(dirBytes); i += FatDirectoryEntrySize {
		if dirBytes[i] == 0x00 {
			// The first zero marks the end of the directory.
			count += (len(dirBytes) - i) / FatDirectoryEntrySize
			return len(dirBytes) - count*FatDirectoryEntrySize, count >= numEntries
		}
		if dirBytes[i] == 0xE5 {
			count++
		} else {
			count = 0
		}

		if count == numEntries {
			return i - (numEntries-1)*FatDirectoryEntrySize, true
		}
	}

	return len(dirBytes) - count*FatDirectoryEntrySize, false
}

func readDirectoryEntries(dirBytes []byte) ([]Entry, error) {
	entries := make([]Entry, 0)

	var longFileNameSum *uint8
	var longFileName []uint16
	for i := 0; i < len(dirBytes); i += FatDirectoryEntrySize {
		if dirBytes[i] == 0x00 {
			break
		}

		if dirBytes[i] == 0xE5 {
			continue
		}

		if dirBytes[i+11] == 0x0F {
			lfn := fatLongFileNameFromBytes(dirBytes[i:])

			// Extract the actual name parts and prepend them (since LFN entries are stored in reverse order)
			namePart := lfn.extractNamePart()

			// this was the first lfn entry, reset lfn
			if lfn.LDIR_Ord&0x40 != 0 {
				longFileName = nil
				longFileNameSum = nil
			}

			// if the checksums didn't match, then discard them
			if longFileNameSum != nil && *longFileNameSum != lfn.LDIR_Chksum {
				continue
			}

			longFileName = append(namePart, longFileName...)
			longFileNameSum = &lfn.LDIR_Chksum
			continue
		}

		fatEntry := fatDirectoryEntryFromBytes(dirBytes[i : i+32])
		entry := Entry{fatDirectoryEntry: fatEntry}

		// check lfn checksum before applying it
		if longFileNameSum != nil && calculateShortNameChecksum(fatEntry.DIR_Name[:]) == *longFileNameSum {
			entry.longFileName = string(utf16.Decode(longFileName))
		}

		// reset lfn
		longFileName = nil
		longFileNameSum = nil

		if !entry.IsVolumeId() {
			entries = append(entries, entry)
		}
	}

	return entries, nil
}

func (fs *FileSystem) findIndexInParentBytes(entry *Entry, parentDirCluster *uint32) (i int, parentDirBytes []byte, err error) {
	if parentDirCluster == nil {
		parentDirBytes, err = fs.getRootDirectoryBytes()
	} else {
		parentDirBytes, err = fs.GetClusterChainBytes(*parentDirCluster)
	}

	if err != nil {
		return -1, nil, err
	}

	for i := 0; i < len(parentDirBytes); i += FatDirectoryEntrySize {
		if parentDirBytes[i] == 0x00 {
			break
		}

		// skip deleted and lfn entries
		if parentDirBytes[i] == 0xE5 || parentDirBytes[i+11] == 0x0F {
			continue
		}

		// check if this is the entry we are looking for
		if [11]byte(parentDirBytes[i:i+11]) == entry.DIR_Name {
			// check it's not an entry with the same name as the volume id
			if parentDirBytes[i+11]&0x08 == 0x08 {
				continue
			}

			// Older images can contain multiple long names with the same
			// short alias. Match the full name before editing the entry.
			start := longNameStart(parentDirBytes, i)
			entries, err := readDirectoryEntries(parentDirBytes[start : i+FatDirectoryEntrySize])
			if err != nil {
				return -1, nil, err
			}
			if len(entries) == 1 && entries[0].hasSameName(entry) {
				return i, parentDirBytes, nil
			}
		}
	}

	return -1, nil, fmt.Errorf("entry not found in parent directory")
}

func longNameStart(dirBytes []byte, entryIndex int) int {
	checksum := calculateShortNameChecksum(dirBytes[entryIndex:])
	start := entryIndex
	for start >= FatDirectoryEntrySize {
		prev := start - FatDirectoryEntrySize
		order := dirBytes[prev]
		if order == 0x00 || order == 0xE5 || dirBytes[prev+11] != 0x0F || dirBytes[prev+13] != checksum {
			break
		}
		start = prev
		if order&0x40 != 0 {
			break
		}
	}
	return start
}

func (fs *FileSystem) createNewEntry(
	newEntName string,
	newEntTime *fatTime,
	newEntAttr uint8,
	newEntCluster uint32,
	parentDirEntries []Entry,
) *Entry {
	shortNameBytes, ntRes := fs.createShortNameBytes(newEntName, parentDirEntries)
	newFatDirEntry := fatDirectoryEntry{
		DIR_Name:         shortNameBytes,
		DIR_Attr:         newEntAttr,
		DIR_NTRes:        ntRes,
		DIR_CrtTimeTenth: newEntTime.tenth,
		DIR_CrtTime:      newEntTime.time,
		DIR_CrtDate:      newEntTime.date,
		DIR_LstAccDate:   newEntTime.date,
		DIR_WrtTime:      newEntTime.time,
		DIR_WrtDate:      newEntTime.date,
		DIR_FileSize:     0,
	}
	newFatDirEntry.setCluster(newEntCluster)

	return &Entry{fatDirectoryEntry: newFatDirEntry, longFileName: newEntName}
}

func directoryEntryItems(entry *Entry) []to32Bytes {
	var items []to32Bytes
	if entry.longFileName != entry.ShortName() {
		for _, lfn := range createLongFileNameEntries(entry.longFileName, calculateShortNameChecksum(entry.DIR_Name[:])) {
			items = append(items, &lfn)
		}
	}
	return append(items, &entry.fatDirectoryEntry)
}

type to32Bytes interface {
	toBytes() [32]byte
}

func (fs *FileSystem) writeEntriesToParent(
	items []to32Bytes,
	parentDirCluster *uint32,
	parentDirBytes []byte,
	atParentByteIndex int,
) error {
	// Move the end marker if this write consumes it.
	moveEndMarker := false
	for i, item := range items {
		start := atParentByteIndex + (FatDirectoryEntrySize * i)
		end := start + FatDirectoryEntrySize
		moveEndMarker = moveEndMarker || parentDirBytes[start] == 0x00
		bytesToWrite := item.toBytes()
		copy(parentDirBytes[start:end], bytesToWrite[:])
	}
	if end := atParentByteIndex + len(items)*FatDirectoryEntrySize; moveEndMarker && end < len(parentDirBytes) {
		parentDirBytes[end] = 0x00
	}

	// write back to disk
	if parentDirCluster == nil {
		// if root, just write it all back since it's in the dedicated root directory area
		_, err := fs.BackendWriter.WriteAt(parentDirBytes, fs.sectorOffset(fs.RootDirectorySectorStart))
		if err != nil {
			return err
		}
	} else {
		// if not root, then write the entire parent directory back to disk, along its cluster chain
		err := fs.writeClusterChain(*parentDirCluster, parentDirBytes)
		if err != nil {
			return err
		}
	}

	return nil
}

func getDotNames() ([11]byte, [11]byte) {
	dot := [11]byte{'.', 0x20, 0x20, 0x20, 0x20, 0x20, 0x20, 0x20, 0x20, 0x20, 0x20}
	dotDot := [11]byte{'.', '.', 0x20, 0x20, 0x20, 0x20, 0x20, 0x20, 0x20, 0x20, 0x20}
	return dot, dotDot

}

func (fs *FileSystem) writeDirectoryEntry(
	newDirEntry *Entry,
	items []to32Bytes,
	newDirCluster uint32,
	parentDirBytes []byte,
	parentDirCluster *uint32,
	atParentByteIndex int,
) ([]byte, error) {
	t := asFatTime(time.Now())
	newDirEntry.setCluster(newDirCluster)

	// create special directory entries
	dot, dotDot := getDotNames()
	dotDirEntry := fatDirectoryEntry{
		DIR_Name:         dot,
		DIR_Attr:         0x10,
		DIR_CrtTimeTenth: t.tenth,
		DIR_CrtTime:      t.time,
		DIR_CrtDate:      t.date,
		DIR_LstAccDate:   t.date,
		DIR_WrtTime:      t.time,
		DIR_WrtDate:      t.date,
		DIR_FileSize:     0,
	}
	dotDirEntry.setCluster(newDirCluster)

	dotDotDirEntry := fatDirectoryEntry{
		DIR_Name:         dotDot,
		DIR_Attr:         0x10,
		DIR_CrtTimeTenth: t.tenth,
		DIR_CrtTime:      t.time,
		DIR_CrtDate:      t.date,
		DIR_LstAccDate:   t.date,
		DIR_WrtTime:      t.time,
		DIR_WrtDate:      t.date,
		DIR_FileSize:     0,
	}
	dotDotDirEntry.setCluster(fs.dotDotCluster(parentDirCluster))

	// create directory bytes for the new directory
	newDirectoryDataBytes := make([]byte, fs.BytesPerCluster)
	dotBytes := dotDirEntry.toBytes()
	dotDotBytes := dotDotDirEntry.toBytes()
	copy(newDirectoryDataBytes[:FatDirectoryEntrySize], dotBytes[:])
	copy(newDirectoryDataBytes[FatDirectoryEntrySize:], dotDotBytes[:])

	// write . and .. into new cluster in data region
	_, err := fs.BackendWriter.WriteAt(newDirectoryDataBytes, fs.sectorOffset(fs.clusterToSector(newDirCluster)))
	if err != nil {
		return nil, err
	}
	if err := fs.writeEntriesToParent(items, parentDirCluster, parentDirBytes, atParentByteIndex); err != nil {
		return nil, err
	}

	return newDirectoryDataBytes, nil
}

func (fs *FileSystem) getAvailableDirectoryEntry(
	nRequired int,
	parentDirCluster *uint32,
	parentDirBytes []byte,
) (int, []byte, error) {
	freeIndex, ok := findAvailableDirectoryEntry(parentDirBytes, nRequired)
	if !ok {
		// if we're in the root directory area we can't expand on fat16
		if parentDirCluster == nil {
			return 0, nil, fmt.Errorf("no available space for creating root directory entry")
		}

		clusters, err := fs.getClusterChain(*parentDirCluster)
		if err != nil {
			return 0, nil, err
		}

		missingBytes := int64(freeIndex + nRequired*FatDirectoryEntrySize - len(parentDirBytes))
		extraCluster, err := fs.allocateClusterChain(missingBytes)
		if err != nil {
			return 0, nil, err
		}
		extraSize := (missingBytes + fs.BytesPerCluster - 1) / fs.BytesPerCluster * fs.BytesPerCluster
		extra := make([]byte, extraSize)
		if err := fs.writeClusterChain(extraCluster, extra); err != nil {
			return 0, nil, errors.Join(err, fs.deleteClusterChain(extraCluster))
		}

		// Append to the tail so the existing directory clusters stay linked.
		err = fs.writeClusterToFats(clusters[len(clusters)-1], extraCluster)
		if err != nil {
			return 0, nil, errors.Join(err, fs.deleteClusterChain(extraCluster))
		}
		parentDirBytes = append(parentDirBytes, extra...)
	}

	return freeIndex, parentDirBytes, nil
}

func (fs *FileSystem) findEntry(path string) (*Entry, *readDirResult, bool, error) {
	dirPath := filepath.Dir(path)
	baseName := filepath.Base(path)

	// if looking for root
	if baseName == "/" {
		rootEntry := fs.createNewEntry(
			"<root>",
			asFatTime(time.Unix(0, 0)),
			0x10,
			0,
			[]Entry{},
		)
		return rootEntry, nil, true, nil
	}

	parent, err := fs.readDir(dirPath, false)
	if err != nil {
		return nil, nil, false, err
	}

	for _, existing := range parent.entries {
		if slices.ContainsFunc(existing.names(), func(name string) bool { return strings.EqualFold(name, baseName) }) {
			return &existing, parent, true, nil
		}
	}

	return nil, parent, false, nil
}

func (fs *FileSystem) removeEntryFromParent(entry *Entry, parentDirCluster *uint32) error {
	entryIndex, parentDirBytes, err := fs.findIndexInParentBytes(entry, parentDirCluster)
	if err != nil {
		return err
	}

	markDirectoryEntryDeleted(parentDirBytes, entryIndex)
	return fs.writeEntriesToParent(nil, parentDirCluster, parentDirBytes, entryIndex)
}

func markDirectoryEntryDeleted(parentDirBytes []byte, entryIndex int) {
	for i := longNameStart(parentDirBytes, entryIndex); i <= entryIndex; i += FatDirectoryEntrySize {
		parentDirBytes[i] = 0xE5
	}
}

func (fs *FileSystem) removeEntryFromParentWithCluster(entry *Entry, parentDirCluster *uint32) error {
	err := fs.removeEntryFromParent(entry, parentDirCluster)
	if err != nil {
		return err
	}

	// remove any allocated clusters from FATs
	cluster := entry.clusterNumber()
	if cluster == 0 {
		return nil
	}

	err = fs.deleteClusterChain(cluster)
	return err
}
