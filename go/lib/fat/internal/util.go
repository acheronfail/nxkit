package internal

import (
	"fmt"
	"strings"
)

func (fs *FileSystem) clusterToSector(cluster uint32) uint32 {
	return (fs.DataSectorStart + (cluster-2)*fs.SectorsPerCluster)
}

func (fs *FileSystem) sectorOffset(sector uint32) int64 {
	// A FAT sector index fits in 32 bits, but its byte offset may exceed 4 GiB.
	return fs.BackendOffset + int64(sector)*int64(fs.BytesPerSector)
}

func (fs *FileSystem) splitPath(path string) ([]string, error) {
	parts := strings.Split(path, "/")
	if len(parts) == 0 {
		return nil, fmt.Errorf("invalid path: %s", path)
	}

	return parts, nil
}

func (fs *FileSystem) GetFatSectorOffset(fatIndex uint32) int64 {
	return fs.sectorOffset(fs.FatsSectorStart + fatIndex*fs.FatSectorCount)
}

func (fs *FileSystem) getFatSectorBytes(fatIndex uint32) ([]byte, error) {
	bytes := make([]byte, int64(fs.FatSectorCount)*int64(fs.BytesPerSector))
	_, err := fs.Backend.ReadAt(bytes, fs.GetFatSectorOffset(fatIndex))
	if err != nil {
		return nil, err
	}

	return bytes, nil
}

func (fs *FileSystem) fatIndices() (start, end uint32) {
	if fs.mirrorFats {
		return 0, uint32(fs.BootSector.BPB_NumFATs)
	}
	return fs.activeFat, fs.activeFat + 1
}

func (fs *FileSystem) rootDirectoryCluster() *uint32 {
	if fs.BootSector.Fat32 != nil {
		return &fs.BootSector.Fat32.BPB_RootClus
	}
	return nil
}

func (fs *FileSystem) dotDotCluster(parent *uint32) uint32 {
	if parent == nil || (fs.BootSector.Fat32 != nil && *parent == fs.BootSector.Fat32.BPB_RootClus) {
		return 0
	}
	return *parent
}

func (fs *FileSystem) getRootDirectoryBytes() ([]byte, error) {
	if cluster := fs.rootDirectoryCluster(); cluster != nil {
		return fs.GetClusterChainBytes(*cluster)
	}
	start := fs.sectorOffset(fs.RootDirectorySectorStart)
	rootDirSize := int(fs.BootSector.BPB_RootEntCnt) * FatDirectoryEntrySize
	b := make([]byte, rootDirSize)
	_, err := fs.Backend.ReadAt(b, start)
	if err != nil {
		return nil, fmt.Errorf("could not read root directory bytes: %w", err)
	}

	return b, nil
}
