package cnmt

import (
	"encoding/binary"
	"fmt"
)

type Metadata struct {
	TitleID               uint64
	ApplicationID         uint64
	Version               uint32
	Type                  byte
	RequiredSystemVersion SystemVersion
	Contents              []ContentRecord
}

func Parse(data []byte) (Metadata, error) {
	const headerSize = 0x20
	if len(data) < headerSize {
		return Metadata{}, fmt.Errorf("truncated CNMT header")
	}
	le := binary.LittleEndian
	extended := int(le.Uint16(data[0x0e:]))
	count := int(le.Uint16(data[0x10:]))
	start := headerSize + extended
	if start+count*contentRecordSize > len(data) {
		return Metadata{}, fmt.Errorf("truncated CNMT content records")
	}
	meta := Metadata{TitleID: le.Uint64(data), Version: le.Uint32(data[8:]), Type: data[0x0c]}
	// DLC stores a required *application* version at the same offset.
	if (meta.Type == TypeApplication || meta.Type == 0x81) && extended >= 12 {
		meta.RequiredSystemVersion = SystemVersion(le.Uint32(data[headerSize+8:]) & 0xffff0000)
	}
	switch meta.Type {
	case TypeApplication:
		meta.ApplicationID = meta.TitleID
	case 0x81, 0x82, 0x83, 0x84:
		if extended >= 8 {
			meta.ApplicationID = le.Uint64(data[headerSize:])
		}
	}
	meta.Contents = make([]ContentRecord, count)
	for i := range meta.Contents {
		chunk := data[start+i*contentRecordSize:][:contentRecordSize]
		record := &meta.Contents[i]
		copy(record.Hash[:], chunk)
		copy(record.NCAID[:], chunk[0x20:])
		copy(record.Size[:], chunk[0x30:])
		record.Type, record.ID = chunk[0x36], chunk[0x37]
	}
	return meta, nil
}

func (r ContentRecord) ByteSize() int64 {
	var size [8]byte
	// Switch 1 content fits in five bytes. Newer CNMT uses byte six for attributes.
	copy(size[:], r.Size[:5])
	return int64(binary.LittleEndian.Uint64(size[:]))
}

func (m Metadata) Kind() string {
	switch m.Type {
	case 1:
		return "System program"
	case 2:
		return "System data"
	case 3:
		return "System update"
	case 4, 5:
		return "Boot image"
	case 0x80:
		return "Application"
	case 0x81:
		return "Update"
	case 0x82:
		return "DLC"
	case 0x83:
		return "Delta"
	case 0x84:
		return "Data patch"
	default:
		return fmt.Sprintf("Type 0x%02x", m.Type)
	}
}

func (r ContentRecord) HasHash() bool {
	return r.Hash != [32]byte{}
}
