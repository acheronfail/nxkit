package switchlink

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"
)

type Title struct {
	ID       string
	Name     string
	Version  string
	Contents []Content
}

type Content struct {
	ID      string
	Version uint32
	Kind    string
	Storage string
}

func decodeCatalog(r io.Reader) ([]Title, error) {
	var titles []Title
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 1024), 2048)
	for scanner.Scan() {
		fields := strings.Split(strings.ToValidUTF8(scanner.Text(), "�"), "\t")
		switch fields[0] {
		case "title":
			if len(fields) != 4 || !validTitleID(fields[1]) || len(titles) >= 32768 {
				return nil, fmt.Errorf("invalid title record")
			}
			titles = append(titles, Title{ID: fields[1], Name: fields[2], Version: fields[3]})
		case "content":
			if len(fields) != 5 || !validTitleID(fields[1]) || len(titles) == 0 {
				return nil, fmt.Errorf("invalid title content record")
			}
			version, err := strconv.ParseUint(fields[2], 10, 32)
			if err != nil {
				return nil, err
			}
			title := &titles[len(titles)-1]
			title.Contents = append(title.Contents, Content{ID: fields[1], Version: uint32(version), Kind: fields[3], Storage: fields[4]})
		default:
			return nil, fmt.Errorf("unknown title record")
		}
	}
	return titles, scanner.Err()
}

func validTitleID(value string) bool {
	if len(value) != 16 {
		return false
	}
	_, err := strconv.ParseUint(value, 16, 64)
	return err == nil
}
