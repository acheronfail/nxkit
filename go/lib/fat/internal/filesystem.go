package internal

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/acheronfail/nxkit/lib/fat"
	"github.com/acheronfail/nxkit/lib/fat/backend"
	"github.com/acheronfail/nxkit/lib/fat/boot_sector"
)

const (
	FatDirectoryEntrySize = 32
)

type FileSystem struct {
	Backend       backend.Storage
	BackendWriter backend.WritableFile
	BackendOffset int64

	BootSector               boot_sector.BootSector
	BytesPerSector           uint32
	BytesPerCluster          int64
	SectorsPerCluster        uint32
	FatSectorCount           uint32
	FatsSectorStart          uint32
	FatsSectorCount          uint32
	RootDirectorySectorStart uint32
	RootDirectorySectorCount uint32
	DataSectorStart          uint32

	Table      FatTable
	randIntn   func(n int) int
	activeFat  uint32
	mirrorFats bool
}

func ReadBootSector(
	disk backend.Storage,
	backendOffset int64,
) (*boot_sector.BootSector, error) {
	bootSectorBytes := make([]byte, 512)
	_, err := disk.ReadAt(bootSectorBytes, backendOffset)
	if err != nil {
		disk.Close()
		return nil, err
	}

	bootSector, err := boot_sector.NewBootSector(bootSectorBytes)
	if err != nil {
		disk.Close()
		return nil, err
	}

	return bootSector, nil
}

func NewFileSystem(
	disk backend.Storage,
	backendOffset int64,
	expectedFatType boot_sector.FatType,
	parseFatTable func(data []byte) FatTable,
) (*FileSystem, error) {
	bootSector, err := ReadBootSector(disk, backendOffset)
	if err != nil {
		return nil, err
	}

	if bootSector.FatType() != expectedFatType {
		disk.Close()
		return nil, fmt.Errorf("not a FAT%d filesystem, got FAT%d", expectedFatType, bootSector.FatType())
	}

	// Calculate the start of the FAT tables
	sectorsPerCluster := uint32(bootSector.BPB_SecPerClus)
	bytesPerSector := uint32(bootSector.BPB_BytsPerSec)
	bytesPerCluster := int64(bytesPerSector * sectorsPerCluster)

	fatSectorCount := bootSector.FatSectorCount()
	fatsSectorStart := uint32(bootSector.BPB_RsvdSecCnt)
	fatsSectorCount := fatSectorCount * uint32(bootSector.BPB_NumFATs)

	rootDirectorySectorStart := fatsSectorStart + fatsSectorCount
	rootDirectorySectorCount := (FatDirectoryEntrySize*uint32(bootSector.BPB_RootEntCnt) + bytesPerSector - 1) / bytesPerSector
	dataSectorStart := rootDirectorySectorStart + rootDirectorySectorCount

	// request write privileges, but don't fail if we don't get them
	diskWriter, err := disk.Writable()
	if err != nil {
		diskWriter = readonlyBackend{
			inner:          disk,
			writePermError: err,
		}
	}

	randFunc := func(n int) int { return rand.Intn(n) }
	fs := &FileSystem{
		Backend:       disk,
		BackendWriter: diskWriter,
		BackendOffset: backendOffset,

		BootSector:               *bootSector,
		BytesPerSector:           bytesPerSector,
		BytesPerCluster:          bytesPerCluster,
		SectorsPerCluster:        sectorsPerCluster,
		FatSectorCount:           fatSectorCount,
		FatsSectorStart:          fatsSectorStart,
		FatsSectorCount:          fatsSectorCount,
		RootDirectorySectorStart: rootDirectorySectorStart,
		RootDirectorySectorCount: rootDirectorySectorCount,
		DataSectorStart:          dataSectorStart,
		randIntn:                 randFunc,

		mirrorFats: true,
	}

	if fs.BootSector.Fat32 != nil && fs.BootSector.Fat32.BPB_ExtFlags&0x80 != 0 {
		fs.mirrorFats = false
		fs.activeFat = uint32(fs.BootSector.Fat32.BPB_ExtFlags & 0x0f)
		if fs.activeFat >= uint32(fs.BootSector.BPB_NumFATs) {
			disk.Close()
			return nil, fmt.Errorf("active FAT index out of range: %d", fs.activeFat)
		}
	}
	readFat := fs.activeFat
	if fs.mirrorFats && fs.BootSector.BPB_NumFATs > 1 {
		// Preserve the existing preference when mirrored copies disagree.
		readFat = 1
	}
	fatBytes, err := fs.getFatSectorBytes(readFat)
	if err != nil {
		disk.Close()
		return nil, err
	}

	fs.Table = parseFatTable(fatBytes)
	// A FAT's last sector can have extra entries beyond the end of the volume.
	fs.Table.maxCluster = min(fs.Table.maxCluster, uint32(bootSector.TotalSize()/bytesPerCluster)+2)
	return fs, nil
}

func (fs *FileSystem) Info() map[string]any {
	return map[string]any{
		"bootSector":               fs.BootSector,
		"bytesPerSector":           fs.BytesPerSector,
		"bytesPerCluster":          fs.BytesPerCluster,
		"sectorsPerCluster":        fs.SectorsPerCluster,
		"fatSectorCount":           fs.FatSectorCount,
		"fatsSectorStart":          fs.FatsSectorStart,
		"fatsSectorCount":          fs.FatsSectorCount,
		"rootDirectorySectorStart": fs.RootDirectorySectorStart,
		"rootDirectorySectorCount": fs.RootDirectorySectorCount,
	}
}

func (fs *FileSystem) Close() error {
	return fs.Backend.Close()
}

func (fs *FileSystem) ReadDir(path string) ([]fat.DirectoryEntry, error) {
	result, err := fs.readDir(path, false)
	if err != nil {
		return nil, err
	}

	entries := make([]fat.DirectoryEntry, len(result.entries))
	for i, entry := range result.entries {
		entries[i] = fat.DirectoryEntry(&stat{
			entry: entry,
			path:  filepath.Join(path, entry.LongName()),
		})
	}
	return entries, nil
}

func (fs *FileSystem) Mkdir(path string) error {
	_, err := fs.readDir(path, true)
	return err
}

// use os.OpenFile flags
// currently supports O_RDONLY and O_CREATE
func (fs *FileSystem) OpenFile(path string, flags int) (fat.File, error) {
	canWrite := flags&os.O_WRONLY != 0 || flags&os.O_RDWR != 0

	existing, parent, found, err := fs.findEntry(path)
	if err != nil {
		return nil, err
	}

	if found {
		if existing.IsDir() {
			return nil, fmt.Errorf("failed to open '%s': is a directory", path)
		}

		// truncate file if requested
		if flags&os.O_TRUNC != 0 {
			if !canWrite {
				return nil, os.ErrPermission
			}

			index, parentDirBytes, err := fs.findIndexInParentBytes(existing, parent.cluster)
			if err != nil {
				return nil, err
			}

			// save existing cluster
			cluster := existing.clusterNumber()

			// set file size to 0 and cluster chain to 0
			existing.DIR_FileSize = 0
			existing.setCluster(0)

			// write truncated entry back to parent
			err = fs.writeEntriesToParent(
				[]to32Bytes{existing},
				parent.cluster,
				parentDirBytes,
				index,
			)
			if err != nil {
				return nil, err
			}

			// remove any allocated clusters from FATs
			if cluster != 0 {
				err = fs.deleteClusterChain(cluster)
				if err != nil {
					return nil, err
				}
			}
		}

		return &fatFile{
			Entry:            *existing,
			parentDirCluster: parent.cluster,
			accessMode:       flags & 0b11,
			fs:               fs,
		}, nil
	}

	if parent == nil {
		return nil, fmt.Errorf("failed to open '%s': no such file or directory", path)
	}

	if flags&os.O_CREATE == 0 {
		return nil, fmt.Errorf("no such file or directory %s", path)
	}

	if !canWrite {
		return nil, os.ErrPermission
	}

	t := asFatTime(time.Now())
	baseName := filepath.Base(path)
	if baseName == "." || baseName == ".." {
		return nil, fmt.Errorf("invalid file name %q", baseName)
	}
	newFileEntry := fs.createNewEntry(baseName, t, 0x00, 0, parent.entries)
	items := directoryEntryItems(newFileEntry)
	startIndex, newParentDirBytes, err := fs.getAvailableDirectoryEntry(len(items), parent.cluster, parent.bytes)
	if err != nil {
		return nil, err
	}

	err = fs.writeEntriesToParent(items, parent.cluster, newParentDirBytes, startIndex)
	if err != nil {
		return nil, err
	}

	return &fatFile{
		Entry:            *newFileEntry,
		parentDirCluster: parent.cluster,
		accessMode:       flags & 0b11,
		fs:               fs,
	}, nil
}

func (fs *FileSystem) Stat(path string) (fat.Stat, error) {
	entry, _, found, err := fs.findEntry(path)
	if err != nil {
		return nil, err
	}

	if !found {
		return nil, fmt.Errorf("no such file or directory %s", path)
	}

	return &stat{entry: *entry, path: path}, nil
}

func (fs *FileSystem) Unlink(path string) error {
	entry, parent, found, err := fs.findEntry(path)
	if err != nil {
		return err
	}

	if !found {
		return fmt.Errorf("no such file or directory %s", path)
	}
	if entry.IsDir() {
		return fmt.Errorf("cannot unlink directory %s", path)
	}
	if entry.IsReadOnly() {
		return fmt.Errorf("cannot unlink read-only file %s", path)
	}

	return fs.removeEntryFromParentWithCluster(entry, parent.cluster)
}

func (fs *FileSystem) Rmdir(path string) error {
	entry, parent, found, err := fs.findEntry(path)
	if err != nil {
		return err
	}

	if !found {
		return fmt.Errorf("no such file or directory %s", path)
	}
	if parent == nil || filepath.Base(path) == "." || filepath.Base(path) == ".." {
		return fmt.Errorf("cannot remove directory %s", path)
	}
	if !entry.IsDir() {
		return fmt.Errorf("cannot rmdir file %s", path)
	}
	if entry.IsReadOnly() {
		return fmt.Errorf("cannot rmdir read-only directory %s", path)
	}

	// check if directory is empty
	entryBytes, err := fs.GetClusterChainBytes(entry.clusterNumber())
	if err != nil {
		return err
	}

	entries, err := readDirectoryEntries(entryBytes)
	if err != nil {
		return err
	}

	// at least 2 for . and ..
	if len(entries) > 2 {
		return fmt.Errorf("directory %s is not empty", path)
	}

	return fs.removeEntryFromParentWithCluster(entry, parent.cluster)
}

// Rename renames (moves) srcPath to dstPath.
// If dstPath already exists and is not a directory, it is replaced.
func (fs *FileSystem) Rename(srcPath, dstPath string) error {
	// find source entry
	srcEntry, srcParent, found, err := fs.findEntry(srcPath)
	if err != nil {
		return err
	}

	if !found {
		return fmt.Errorf("no such file or directory %s", srcPath)
	}
	if srcParent == nil || filepath.Base(srcPath) == "." || filepath.Base(srcPath) == ".." {
		return fmt.Errorf("cannot rename directory %s", srcPath)
	}
	if srcEntry.IsReadOnly() {
		return fmt.Errorf("cannot rename read-only file %s", srcPath)
	}

	// find destination entry (if it exists)
	dstEntry, dstParent, found, err := fs.findEntry(dstPath)
	if err != nil {
		return err
	}
	baseName := filepath.Base(dstPath)
	if dstParent == nil || baseName == "." || baseName == ".." {
		return fmt.Errorf("cannot rename to directory %s", dstPath)
	}
	if srcEntry.IsDir() && slices.Contains(dstParent.ancestors, srcEntry.clusterNumber()) {
		return fmt.Errorf("cannot move directory %s into itself", srcPath)
	}

	sameParent := srcParent.cluster == nil && dstParent.cluster == nil ||
		srcParent.cluster != nil && dstParent.cluster != nil && *srcParent.cluster == *dstParent.cluster
	sameEntry := found && sameParent && srcEntry.hasSameName(dstEntry)
	// Referring to the source by its current name or an alias is a no-op.
	// A case-only rename still updates the spelling stored on disk.
	if sameEntry && (srcEntry.LongName() == baseName || !strings.EqualFold(srcEntry.LongName(), baseName)) {
		return nil
	}
	if found {
		if !sameEntry && dstEntry.IsDir() {
			return fmt.Errorf("cannot rename to directory %s", dstPath)
		}
		if dstEntry.IsReadOnly() {
			return fmt.Errorf("cannot rename to read-only file %s", dstPath)
		}

		// Stage the replacement and deletion together in the destination buffer.
		index, dirBytes, err := fs.findIndexInParentBytes(dstEntry, dstParent.cluster)
		if err != nil {
			return err
		}
		markDirectoryEntryDeleted(dirBytes, index)
		dstParent.bytes = dirBytes
		dstParent.entries = slices.DeleteFunc(dstParent.entries, func(entry Entry) bool {
			return entry.hasSameName(dstEntry)
		})
	}

	newEntry := srcEntry.clone()
	newEntry.longFileName = baseName
	newEntry.DIR_Name, newEntry.DIR_NTRes = fs.createShortNameBytes(baseName, dstParent.entries)
	items := directoryEntryItems(&newEntry)
	startIndex, newParentDirBytes, err := fs.getAvailableDirectoryEntry(len(items), dstParent.cluster, dstParent.bytes)
	if err != nil {
		return err
	}

	err = fs.writeEntriesToParent(items, dstParent.cluster, newParentDirBytes, startIndex)
	if err != nil {
		return err
	}
	if sameEntry {
		return nil
	}

	// if dir, update ".." to point to new parent
	if newEntry.IsDir() && !sameParent {
		cluster := newEntry.clusterNumber()
		_, dotDot := getDotNames()
		parentEntry := Entry{fatDirectoryEntry: fatDirectoryEntry{DIR_Name: dotDot}}
		index, dirBytes, err := fs.findIndexInParentBytes(&parentEntry, &cluster)
		if err != nil {
			return err
		}

		entry := fatDirectoryEntryFromBytes(dirBytes[index : index+FatDirectoryEntrySize])
		entry.setCluster(fs.dotDotCluster(dstParent.cluster))

		err = fs.writeEntriesToParent(
			[]to32Bytes{&entry},
			&cluster,
			dirBytes,
			index,
		)
		if err != nil {
			return err
		}
	}

	if err := fs.removeEntryFromParent(srcEntry, srcParent.cluster); err != nil {
		return err
	}
	if found && dstEntry.clusterNumber() != 0 && dstEntry.clusterNumber() != srcEntry.clusterNumber() {
		return fs.deleteClusterChain(dstEntry.clusterNumber())
	}
	return nil
}

func (fs *FileSystem) GetVolumeId() (string, error) {
	dirBytes, err := fs.getRootDirectoryBytes()
	if err != nil {
		return "", err
	}

	for i := 0; i < len(dirBytes); i += FatDirectoryEntrySize {
		// at the end, didn't find it
		if dirBytes[i] == 0x00 {
			break
		}

		// skip deleted or lfn entries
		if dirBytes[i] == 0xE5 || dirBytes[i+11] == 0x0F {
			continue
		}

		// find the volume id entry
		if dirBytes[i+11]&0x08 == 0x08 {
			entry := Entry{fatDirectoryEntry: fatDirectoryEntryFromBytes(dirBytes[i:])}
			return entry.ShortName(), nil
		}
	}

	return "", os.ErrNotExist
}

// TODO: reformat fs
// TODO: utils:
//	- defragmentation operation (since renames and such will cause fragmentation with lfn support)
//		or, alternatively re-write the entire directory clusters in a de-fragmented state each time
//	- clean up garbage lfn entries (when other systems without lfn use the disk)
