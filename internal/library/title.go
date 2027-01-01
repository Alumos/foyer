package library

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var yearPattern = regexp.MustCompile(`^(.+?)[\s._\-(（\[【]+((?:19|20)\d{2})(?:\D|$)`)

// parseName 从文件名取片名和年份，没有年份时为 0。完整的识别规则在阶段 2 做。
func parseName(name string) (title string, year int) {
	title = strings.TrimSuffix(name, filepath.Ext(name))
	if m := yearPattern.FindStringSubmatch(title); m != nil {
		title = m[1]
		year, _ = strconv.Atoi(m[2])
	}
	cleaned := strings.Join(strings.FieldsFunc(title, func(r rune) bool { return r == '.' || r == '_' || r == ' ' }), " ")
	if cleaned == "" {
		return name, year
	}
	return cleaned, year
}
