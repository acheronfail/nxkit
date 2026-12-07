package internal

import (
	"errors"
	"fmt"
)

func (fs *FileSystem) writeClusterToFats(cluster, target uint32) error {
	return fs.Table.SetClusterTarget(fs, cluster, target)
}

func (fs *FileSystem) allocateClusterChain(bytesRequired int64) (uint32, error) {
	nClustersRequired := max(1, (bytesRequired+fs.BytesPerCluster-1)/fs.BytesPerCluster)
	if nClustersRequired > int64(fs.Table.GetMaxCluster())-2 {
		return 0, fmt.Errorf("no available clusters")
	}

	// Find enough free clusters before changing either FAT copy.
	var free []uint32
	for cluster := uint32(2); cluster < fs.Table.GetMaxCluster(); cluster++ {
		if fs.Table.GetClusterTarget(cluster) == 0x0000 {
			free = append(free, cluster)
			if int64(len(free)) == nClustersRequired {
				break
			}
		}
	}
	if int64(len(free)) != nClustersRequired {
		return 0, fmt.Errorf("no available clusters")
	}

	target := fs.Table.GetEoc()
	for i := len(free) - 1; i >= 0; i-- {
		cluster := free[i]
		if err := fs.writeClusterToFats(cluster, target); err != nil {
			for _, allocated := range free[i+1:] {
				if cleanupErr := fs.writeClusterToFats(allocated, 0); cleanupErr != nil {
					err = errors.Join(err, cleanupErr)
				}
			}
			return 0, err
		}
		target = cluster
	}
	return free[0], nil
}

func (fs *FileSystem) getClusterChain(startCluster uint32) ([]uint32, error) {
	var clusters []uint32
	seen := make(map[uint32]struct{})
	currentCluster := startCluster
	for {
		if currentCluster < 2 || currentCluster >= fs.Table.GetMaxCluster() {
			return nil, fmt.Errorf("cluster number out of range: %d", currentCluster)
		}
		if _, ok := seen[currentCluster]; ok {
			return nil, fmt.Errorf("cluster chain repeats cluster %d", currentCluster)
		}
		seen[currentCluster] = struct{}{}
		clusters = append(clusters, currentCluster)
		nextCluster := fs.Table.GetClusterTarget(currentCluster)

		if fs.Table.IsEoc(nextCluster) {
			break
		}
		currentCluster = nextCluster
	}

	return clusters, nil
}

func (fs *FileSystem) GetClusterChainBytes(startCluster uint32) ([]byte, error) {
	clusterChain, err := fs.getClusterChain(startCluster)
	if err != nil {
		return nil, err
	}

	var bytes []byte
	for _, cluster := range clusterChain {
		clusterBytes := make([]byte, fs.BytesPerCluster)
		fileOffset := fs.sectorOffset(fs.clusterToSector(cluster))
		_, err := fs.Backend.ReadAt(clusterBytes, fileOffset)
		if err != nil {
			return nil, fmt.Errorf("failed to read cluster data: %w", err)
		}

		bytes = append(bytes, clusterBytes...)
	}

	return bytes, nil
}

func (fs *FileSystem) writeClusterChain(clusterStart uint32, clusterBytes []byte) error {
	clusterChain, err := fs.getClusterChain(clusterStart)
	if err != nil {
		return err
	}

	for i, cluster := range clusterChain {
		toWrite := make([]byte, fs.BytesPerCluster)
		copy(toWrite, clusterBytes[int64(i)*fs.BytesPerCluster:int64(i+1)*fs.BytesPerCluster])
		_, err := fs.BackendWriter.WriteAt(toWrite, fs.sectorOffset(fs.clusterToSector(cluster)))
		if err != nil {
			return err
		}
	}

	return nil
}

func (fs *FileSystem) deleteClusterChain(clusterStart uint32) error {
	clusterChain, err := fs.getClusterChain(clusterStart)
	if err != nil {
		return err
	}

	for _, cluster := range clusterChain {
		err := fs.writeClusterToFats(cluster, 0x0000)
		if err != nil {
			return err
		}
	}

	return nil
}

func (fs *FileSystem) extendClusterChain(clusterStart uint32, totalBytesNeeded int64) error {
	clusterChain, err := fs.getClusterChain(clusterStart)
	if err != nil {
		return err
	}

	extraBytes := totalBytesNeeded - int64(len(clusterChain))*fs.BytesPerCluster
	if extraBytes <= 0 {
		return nil
	}

	extraCluster, err := fs.allocateClusterChain(extraBytes)
	if err != nil {
		return err
	}
	if err := fs.writeClusterToFats(clusterChain[len(clusterChain)-1], extraCluster); err != nil {
		return errors.Join(err, fs.deleteClusterChain(extraCluster))
	}

	return nil
}
