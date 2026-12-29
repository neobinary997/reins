package csvfix

import (
	"encoding/csv"
	"strings"
)

// ParseLine parses one CSV record. An empty line returns a non-nil empty slice and no error.
func ParseLine(line string) ([]string, error) {
	return csv.NewReader(strings.NewReader(line)).Read()
}
