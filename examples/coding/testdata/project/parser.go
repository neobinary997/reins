package csvfix

import "strings"

// ParseLine parses one CSV record. An empty line returns a non-nil empty slice and no error.
func ParseLine(line string) ([]string, error) {
	if line == "" {
		return []string{}, nil
	}
	return strings.Split(line, ","), nil
}
