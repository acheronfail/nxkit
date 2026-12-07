package gui

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/acheronfail/nxkit/lib/fat/backend"
	"github.com/acheronfail/nxkit/lib/keys"
	"github.com/acheronfail/nxkit/lib/nand"
	"github.com/acheronfail/nxkit/lib/xtsn"
	"github.com/diskfs/go-diskfs/partition/gpt"
)

type nandPartitionInspection struct {
	raw         *io.SectionReader
	image       *io.SectionReader
	imageLabel  string
	imageSuffix string
	sections    []nandInspectionSection
}

type nandInspectionSection struct {
	title   string
	fields  []nandInspectionField
	message string
}

type nandInspectionField struct{ name, value string }

func inspectNandPartition(dump backend.Storage, part *gpt.Partition, keyset *keys.Keys) (nandPartitionInspection, error) {
	region, err := nand.OpenRawPartition(dump, part)
	if err != nil {
		return nandPartitionInspection{}, err
	}
	inspection := nandPartitionInspection{raw: region}
	switch nxPartitionInfoFor(part).format {
	case "cal0":
		inspection.imageLabel, inspection.imageSuffix = "CAL0", "cal0"
		section := nandInspectionSection{title: "Calibration data · CAL0"}
		storage := "Console-specific BIS encryption (key 00)"
		if partitionHasMagic(dump, part, nxPartitionInfoFor(part)) {
			storage = "Plaintext"
		}
		section.fields = []nandInspectionField{{"Storage", storage}}
		decrypted, err := openNandPartitionBackend(dump, part, keyset)
		if err != nil {
			section.message = "CAL0 is unavailable. " + err.Error()
			inspection.sections = append(inspection.sections, section)
			break
		}
		_, start, size := region.Outer()
		plain := io.NewSectionReader(decrypted, start, size)
		info, err := nand.ReadCAL0(plain)
		if err != nil {
			section.message = "CAL0 is unavailable. " + err.Error()
			inspection.sections = append(inspection.sections, section)
			break
		}
		integrity := "Mismatch"
		if info.BodyHashValid {
			integrity = "Verified"
			inspection.image = io.NewSectionReader(plain, 0, info.Size)
		}
		section.fields = append(section.fields,
			nandInspectionField{"Version", fmt.Sprint(info.Version)},
			nandInspectionField{"Model code", fmt.Sprintf("0x%04X", info.Model)},
			nandInspectionField{"Update count", fmt.Sprint(info.UpdateCount)},
			nandInspectionField{"Image size", nandInspectionSize(info.Size)},
			nandInspectionField{"Body size", nandInspectionSize(info.BodySize)},
			nandInspectionField{"Body checksum", integrity},
			nandInspectionField{"Expected SHA-256", fmt.Sprintf("%x", info.BodyHash)},
		)
		if len(info.WLANCountries) > 0 {
			section.fields = append(section.fields, nandInspectionField{"WLAN country codes", strings.Join(info.WLANCountries, ", ")})
		}
		inspection.sections = append(inspection.sections, section)
	case "bcpkg2":
		inspection.imageLabel, inspection.imageSuffix = "Package2", "package2"
		var sections []nandInspectionSection
		inspection.image, sections = inspectPackage2(region, keyset)
		inspection.sections = append(inspection.sections, sections[0], inspectBootConfig(region))
		inspection.sections = append(inspection.sections, sections[1:]...)
	default:
		return nandPartitionInspection{}, fmt.Errorf("unsupported partition type %s", part.Type)
	}
	return inspection, nil
}

func inspectBootConfig(region *io.SectionReader) nandInspectionSection {
	section := nandInspectionSection{title: "BootConfig", fields: []nandInspectionField{
		{"Partition offset", "0x0000"}, {"Structure size", nandInspectionSize(nand.BootConfigSize)},
	}}
	config, err := nand.ReadBootConfig(region)
	if err != nil {
		section.message = err.Error()
		return section
	}
	if config.Empty {
		section.fields = append(section.fields, nandInspectionField{"Contents", "All zeroes (typical on retail consoles)"})
		return section
	}
	section.fields = append(section.fields,
		nandInspectionField{"Version", fmt.Sprintf("0x%08X", config.Version)},
		nandInspectionField{"Signed version", fmt.Sprintf("0x%X", config.SignedVersion)},
		nandInspectionField{"Signature", nandSignatureStatus(config.HasSignature)},
		nandInspectionField{"Debug flag", nandFlagStatus(config.DebugEnabled)},
		nandInspectionField{"Allow plaintext Package2", nandFlagStatus(config.Package2PlaintextAllowed)},
		nandInspectionField{"Allow unsigned Package2", nandFlagStatus(config.Package2UnsignedAllowed)},
	)
	return section
}

func inspectPackage2(region *io.SectionReader, keyset *keys.Keys) (*io.SectionReader, []nandInspectionSection) {
	section := nandInspectionSection{title: "Package2", fields: []nandInspectionField{{"Partition offset", fmt.Sprintf("0x%04X", nand.Package2Offset)}}}
	image, err := nand.OpenPackage2(region)
	if errors.Is(err, nand.ErrEmptyPackage2) {
		section.fields = append(section.fields, nandInspectionField{"Header", "Empty"})
		return nil, []nandInspectionSection{section}
	}
	if err != nil {
		section.message = err.Error()
		return nil, []nandInspectionSection{section}
	}
	var packageKeys [][]byte
	if keyset != nil {
		packageKeys = keyset.Package2Key
	}
	info, err := nand.ReadPackage2Info(image, packageKeys)
	section.fields = append(section.fields,
		nandInspectionField{"Image size", nandInspectionSize(image.Size())},
		nandInspectionField{"Key generation", fmt.Sprintf("0x%02X", info.KeyGeneration)},
		nandInspectionField{"Signature", nandSignatureStatus(info.HasSignature)},
	)
	if err != nil {
		section.message = err.Error()
		return image, []nandInspectionSection{section}
	}
	storage := "Plaintext"
	if info.KeyIndex >= 0 {
		storage = fmt.Sprintf("AES-CTR · package2_key_%02x", info.KeyIndex)
	}
	section.fields = append(section.fields,
		nandInspectionField{"Storage", storage},
		nandInspectionField{"Package2 version", fmt.Sprintf("0x%02X", info.Version)},
		nandInspectionField{"Bootloader version", fmt.Sprintf("0x%02X", info.BootVersion)},
		nandInspectionField{"Base offset", fmt.Sprintf("0x%08X", info.BaseOffset)},
	)
	sections := []nandInspectionSection{section}
	if len(info.Sections) > 0 {
		contents := nandInspectionSection{title: "Package2 sections"}
		for _, entry := range info.Sections {
			name := fmt.Sprintf("Section %d", entry.Index)
			switch entry.Index {
			case 0:
				name = "Kernel"
			case 1:
				name = "INI1"
			}
			integrity := "SHA-256 mismatch"
			if entry.HashValid {
				integrity = "SHA-256 verified"
			}
			contents.fields = append(contents.fields, nandInspectionField{name,
				fmt.Sprintf("%s · Load offset 0x%08X · %s", formatBytes(entry.Size), entry.LoadOffset, integrity)})
		}
		sections = append(sections, contents)
	}
	modules := nandInspectionSection{title: "System modules", message: info.ModulesError}
	for _, module := range info.Modules {
		name := module.Name
		if name == "" {
			name = "Unnamed module"
		}
		modules.fields = append(modules.fields, nandInspectionField{name,
			fmt.Sprintf("ID %016X · Version %d · %s", module.ProgramID, module.Version, formatBytes(module.Size))})
	}
	if len(info.Modules) == 0 && modules.message == "" {
		modules.message = "INI1 contains zero modules."
	}
	return image, append(sections, modules)
}

func nandInspectionSize(size int64) string {
	if size < 1024 {
		return formatBytes(size)
	}
	return fmt.Sprintf("%s (%d bytes)", formatBytes(size), size)
}

func nandSignatureStatus(present bool) string {
	if present {
		return "Present (unverified)"
	}
	return "Absent"
}

func nandFlagStatus(set bool) string {
	if set {
		return "Set"
	}
	return "Clear"
}

func exportNandPartition(dump backend.Storage, source *io.SectionReader, destination string) error {
	// Stage an exact copy before replacing the destination, and protect every open dump part.
	file, err := os.CreateTemp(filepath.Dir(destination), ".nxkit-nand-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, copyErr := io.CopyN(file, io.NewSectionReader(source, 0, source.Size()), source.Size())
	if err := errors.Join(copyErr, file.Close()); err != nil {
		return err
	}
	info, err := os.Stat(destination)
	if err == nil {
		same, err := nand.IsDumpFile(dump, info)
		if err != nil {
			return err
		}
		if same {
			return fmt.Errorf("choose a destination outside the open dump and its parts")
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("choose a regular file as the export destination")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Rename(file.Name(), destination)
}

func restoreNandPartition(dump backend.Storage, part *gpt.Partition, keyset *keys.Keys, source string, wholePartition bool) error {
	region, err := nand.OpenRawPartition(dump, part)
	if err != nil {
		return err
	}
	// PRODINFO and BCPKG2 are at most 8 MiB. Bound the restore buffers even for a malformed GPT.
	if region.Size() > 8*1024*1024 {
		return fmt.Errorf("partition size exceeds 8 MiB")
	}
	file, err := os.Open(source)
	if err != nil {
		return err
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil {
		return err
	}
	if !stat.Mode().IsRegular() || stat.Size() <= 0 || stat.Size() > region.Size() || wholePartition && stat.Size() != region.Size() {
		return fmt.Errorf("backup must be a regular file of the expected size for this partition")
	}
	data := make([]byte, stat.Size())
	if _, err := io.ReadFull(file, data); err != nil {
		return err
	}
	if _, err := io.ReadFull(file, make([]byte, 1)); err != io.EOF {
		return fmt.Errorf("backup size changed while it was being read")
	}
	original := make([]byte, region.Size())
	if _, err := region.ReadAt(original, 0); err != nil {
		return err
	}
	var replacement []byte
	switch nxPartitionInfoFor(part).format {
	case "cal0":
		replacement, err = prepareCAL0Restore(original, data, keyset, wholePartition)
	case "bcpkg2":
		if wholePartition {
			// A raw backup preserves BootConfig, padding and factory repair variants byte for byte.
			replacement = data
			break
		}
		var size int64
		size, err = nand.ReadPackage2Size(binaryImageReader(data))
		if err == nil {
			if int64(len(data)) != size || nand.Package2Offset+size > int64(len(original)) {
				return fmt.Errorf("Package2 image size does not match its header or exceeds the partition")
			}
			replacement = bytes.Clone(original)
			copy(replacement[nand.Package2Offset:], data)
		}
	default:
		return fmt.Errorf("unsupported partition type %s", part.Type)
	}
	if err != nil {
		return err
	}
	return nand.RestoreRawPartition(dump, part, original, replacement)
}

func prepareCAL0Restore(original, data []byte, keyset *keys.Keys, wholePartition bool) ([]byte, error) {
	magic := []byte("CAL0")
	targetPlain := bytes.HasPrefix(original, magic)
	sourcePlain := bytes.HasPrefix(data, magic)
	ciphers, cipherErr := nandBISCiphers(keyset, 0)
	targetCipher := matchCAL0Cipher(original, ciphers)
	plain := data
	if wholePartition && !sourcePlain {
		if targetPlain {
			return nil, fmt.Errorf("use a plaintext raw backup for this plaintext partition")
		}
		// Raw ciphertext can be restored byte for byte without keys. When a key is
		// configured, verify the backup belongs to that key before writing it.
		if keyset == nil || len(keyset.BisKey) == 0 || len(keyset.BisKey[0]) == 0 {
			return data, nil
		}
		if cipherErr != nil {
			return nil, cipherErr
		}
		cipher := matchCAL0Cipher(data, ciphers)
		if cipher == nil {
			return nil, fmt.Errorf("invalid CAL0 backup: the configured BIS key could not decrypt it")
		}
		if targetCipher != nil && targetCipher != cipher {
			return nil, fmt.Errorf("raw CAL0 backup uses a different BIS key order from the target; use Restore CAL0 with a plaintext image")
		}
		plain = bytes.Clone(data)
		cipher.Decrypt(plain, 0)
	}
	info, err := nand.ReadCAL0(binaryImageReader(plain))
	if err != nil {
		return nil, fmt.Errorf("invalid CAL0 backup: %w", err)
	}
	if !info.BodyHashValid {
		return nil, fmt.Errorf("CAL0 backup body checksum mismatch")
	}
	if wholePartition {
		if sourcePlain && !targetPlain && targetCipher != nil {
			return nil, fmt.Errorf("use an encrypted raw backup or Restore CAL0 for this encrypted partition")
		}
		return data, nil
	}
	if int64(len(data)) != info.Size {
		return nil, fmt.Errorf("CAL0 image size does not match its header")
	}
	replacement := bytes.Clone(original)
	if targetPlain {
		copy(replacement, data)
		return replacement, nil
	}
	if cipherErr != nil {
		return nil, cipherErr
	}
	if targetCipher == nil {
		return nil, fmt.Errorf("couldn’t identify the target’s CAL0 encryption with the configured keys; use a raw backup")
	}
	targetCipher.Decrypt(replacement, 0)
	copy(replacement, data)
	targetCipher.Encrypt(replacement, 0)
	return replacement, nil
}

func matchCAL0Cipher(data []byte, ciphers []*xtsn.XtsnCipher) *xtsn.XtsnCipher {
	if len(data) < 16 {
		return nil
	}
	var header [16]byte
	for _, cipher := range ciphers {
		copy(header[:], data[:16])
		cipher.Decrypt(header[:], 0)
		if string(header[:4]) == "CAL0" {
			return cipher
		}
	}
	return nil
}

func binaryImageReader(data []byte) *io.SectionReader {
	return io.NewSectionReader(bytes.NewReader(data), 0, int64(len(data)))
}
