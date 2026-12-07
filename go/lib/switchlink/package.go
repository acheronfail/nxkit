package switchlink

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

var Extensions = []string{".nsp", ".nsz", ".xci", ".xcz"}

type packagePart struct {
	file *os.File
	size int64
	mod  time.Time
}

type Package struct {
	Name   string
	size   int64
	parts  []packagePart
	data   *bytes.Reader
	folder *folderSource
}

func isPackageName(name string) bool {
	for _, ext := range Extensions {
		if strings.EqualFold(filepath.Ext(name), ext) {
			return true
		}
	}
	return false
}

// OpenPackage accepts a package, its first numbered part, or a Switch archive folder.
func OpenPackage(path string) (*Package, error) {
	stat, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	name := filepath.Base(path)
	parts := []string{path}
	switch {
	case stat.IsDir() && isPackageName(name):
		parts, err = numberedParts(path, "")
	case strings.HasSuffix(name, ".00") && isPackageName(strings.TrimSuffix(name, ".00")):
		name = strings.TrimSuffix(name, ".00")
		parts, err = numberedParts(filepath.Dir(path), name+".")
	case name == "00" && isPackageName(filepath.Base(filepath.Dir(path))):
		dir := filepath.Dir(path)
		name = filepath.Base(dir)
		parts, err = numberedParts(dir, "")
	case stat.IsDir() || !isPackageName(name):
		return nil, errors.New("choose an NSP, NSZ, XCI, XCZ, or the first part of a split package")
	}
	if err != nil {
		return nil, err
	}
	return openTransferParts(name, parts, false)
}

func openTransferParts(name string, parts []string, allowEmpty bool) (*Package, error) {
	pkg := &Package{Name: name}
	for _, part := range parts {
		info, err := os.Stat(part)
		if err != nil || !info.Mode().IsRegular() {
			pkg.Close()
			return nil, fmt.Errorf("invalid file %q", filepath.Base(part))
		}
		f, err := os.Open(part)
		if err != nil {
			pkg.Close()
			return nil, err
		}
		info, err = f.Stat()
		if err != nil || !info.Mode().IsRegular() || (!allowEmpty && info.Size() == 0) || info.Size() > 1<<50-pkg.size {
			f.Close()
			pkg.Close()
			return nil, fmt.Errorf("invalid file %q", filepath.Base(part))
		}
		pkg.parts = append(pkg.parts, packagePart{file: f, size: info.Size(), mod: info.ModTime()})
		pkg.size += info.Size()
	}
	return pkg, nil
}

func numberedParts(dir, prefix string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var numbers []int
	for _, entry := range entries {
		suffix, ok := strings.CutPrefix(entry.Name(), prefix)
		if !ok || len(suffix) != 2 || suffix[0] < '0' || suffix[0] > '9' || suffix[1] < '0' || suffix[1] > '9' {
			continue
		}
		numbers = append(numbers, int(suffix[0]-'0')*10+int(suffix[1]-'0'))
	}
	sort.Ints(numbers)
	parts := make([]string, 0, len(numbers))
	for i, number := range numbers {
		if number != i {
			return nil, fmt.Errorf("split package is missing part %02d", i)
		}
		parts = append(parts, filepath.Join(dir, fmt.Sprintf("%s%02d", prefix, number)))
	}
	if len(parts) == 0 {
		return nil, errors.New("split package is missing part 00")
	}
	return parts, nil
}

func (p *Package) Size() int64 { return p.size }

func (p *Package) Close() {
	if p.folder != nil {
		p.folder.close()
	}
	for _, part := range p.parts {
		part.file.Close()
	}
}

// CheckUnchanged detects size or modification-time changes while the package is open.
func (p *Package) CheckUnchanged() error {
	for _, part := range p.parts {
		info, err := part.file.Stat()
		if err != nil {
			return err
		}
		if info.Size() != part.size || !info.ModTime().Equal(part.mod) {
			return errors.New("the selected package changed while it was open")
		}
	}
	return nil
}

func (p *Package) ReadAt(b []byte, offset int64) (int, error) {
	if offset < 0 {
		return 0, errors.New("negative package offset")
	}
	if p.data != nil {
		return p.data.ReadAt(b, offset)
	}
	if p.folder != nil {
		return p.folder.ReadAt(b, offset)
	}
	read := 0
	for _, part := range p.parts {
		if len(b) == 0 {
			break
		}
		if offset >= part.size {
			offset -= part.size
			continue
		}
		count := min(int64(len(b)), part.size-offset)
		n, err := part.file.ReadAt(b[:count], offset)
		read += n
		if err != nil {
			return read, err
		}
		b = b[n:]
		offset = 0
	}
	if len(b) > 0 {
		return read, io.EOF
	}
	return read, nil
}
