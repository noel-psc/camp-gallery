package roster

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

type Row struct {
	Line        int
	ClassName   string
	StudentCode string
	Name        string
	GroupNo     int
	Status      string // new | unchanged | update_conflict | error
	Detail      string
	ExistingID  int64
}

type Preview struct {
	Rows          []Row
	NewCount      int
	Unchanged     int
	ConflictCount int
	ErrorCount    int
}

func GroupNumber(raw string) (int, bool) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "第")
	s = strings.TrimSuffix(s, "组")
	s = strings.TrimSpace(s)
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > MaxGroups {
		return 0, false
	}
	return n, true
}

func splitCollaborativeRosterFields(line string) []string {
	if strings.ContainsRune(line, '\t') {
		return strings.Split(line, "\t")
	}
	if strings.ContainsAny(line, ",，") {
		return strings.Split(strings.ReplaceAll(line, "，", ","), ",")
	}
	return strings.Fields(line)
}

func ParseGroups(raw string, groupCount int) ([]Row, error) {
	if !utf8.ValidString(raw) {
		return nil, errors.New("名单内容不是有效的 UTF-8 文本；如使用 Excel/WPS 导出，请另存为 UTF-8 CSV 或直接复制粘贴表格")
	}
	raw = strings.TrimPrefix(raw, "\xef\xbb\xbf")
	var rows []Row
	for i, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := splitCollaborativeRosterFields(line)
		for idx := range parts {
			parts[idx] = strings.TrimSpace(strings.Trim(parts[idx], `"`))
		}
		// Skip header line only when it is genuinely a header (not a class name like "四年级1班").
		if i == 0 && len(parts) >= 3 {
			validGroup := false
			if len(parts) >= 4 {
				_, validGroup = GroupNumber(parts[3])
			}
			if !validGroup && (strings.TrimSpace(parts[0]) == "班级" || strings.Contains(parts[1], "学号") || strings.Contains(parts[1], "编号") || strings.Contains(parts[2], "姓名")) {
				continue
			}
		}
		row := Row{Line: i + 1}
		if len(parts) < 4 {
			row.Status = "error"
			row.Detail = "缺项：请按“班级, 学号或编号, 姓名, 小组号”四列填写"
			rows = append(rows, row)
			continue
		}
		row.ClassName = parts[0]
		row.StudentCode = parts[1]
		row.Name = strings.Join(strings.Fields(parts[2]), " ")
		groupNo, ok := GroupNumber(parts[3])
		row.GroupNo = groupNo
		switch {
		case row.ClassName == "" || len([]rune(row.ClassName)) > 80:
			row.Status = "error"
			row.Detail = "班级须为 1–80 个字"
		case !numberPattern.MatchString(row.StudentCode):
			row.Status = "error"
			row.Detail = "学号或活动编号须为 1–32 位字母、数字或连字符"
		case row.Name == "" || len([]rune(row.Name)) > 80:
			row.Status = "error"
			row.Detail = "姓名须为 1–80 个字"
		case !ok || groupNo > groupCount:
			row.Status = "error"
			row.Detail = fmt.Sprintf("小组号无效：本期仅有第 1–%d 组", groupCount)
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		return nil, errors.New("请填写至少一行学生名单")
	}
	if len(rows) > 300 {
		return nil, errors.New("单次最多导入 300 行学生名单")
	}
	return rows, nil
}

const MaxGroups = 30
