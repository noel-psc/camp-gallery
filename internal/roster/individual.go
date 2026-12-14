package roster

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var numberPattern = regexp.MustCompile(`^[A-Za-z0-9-]{1,32}$`)

func ValidNumber(value string) bool { return numberPattern.MatchString(value) }

type Entry struct{ Number, Name string }

func ParseIndividual(text string) ([]Entry, error) {
	var entries []Entry
	seen := map[string]bool{}
	for i, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.FieldsFunc(line, func(r rune) bool { return r == ' ' || r == '\t' || r == ',' || r == '，' })
		if len(parts) < 2 || !numberPattern.MatchString(parts[0]) {
			return nil, fmt.Errorf("第 %d 行请按“学号 姓名”填写", i+1)
		}
		name := strings.TrimSpace(strings.Join(parts[1:], " "))
		if len([]rune(name)) > 80 {
			return nil, fmt.Errorf("第 %d 行姓名过长", i+1)
		}
		if seen[parts[0]] {
			return nil, fmt.Errorf("第 %d 行学号重复，请核对名单", i+1)
		}
		seen[parts[0]] = true
		entries = append(entries, Entry{parts[0], name})
	}
	if len(entries) == 0 || len(entries) > 200 {
		return nil, errors.New("请填写 1–200 行学号和姓名")
	}
	return entries, nil
}
