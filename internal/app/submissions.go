package app

import (
	"encoding/csv"
	"net/http"
	"strconv"

	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/export"
	"sweet-camp/internal/individual"
)

// The caller supplies the same filtered rows rendered on the roster page.
func writeSubmissions(w http.ResponseWriter, activity string, personal []individual.Student, grouped []collaborative.Student) error {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="submissions.csv"`)
	w.Header().Set("Cache-Control", "no-store")
	if _, err := w.Write([]byte("\xef\xbb\xbf")); err != nil {
		return err
	}
	out := csv.NewWriter(w)
	if err := out.Write([]string{"活动", "班级", "编号", "姓名", "小组", "个人作品数", "提交状态"}); err != nil {
		return err
	}
	row := func(class, number, name, group string, count int) error {
		status := "未提交"
		if count > 0 {
			status = "已提交"
		}
		return out.Write([]string{export.Cell(activity), export.Cell(class), export.Cell(number), export.Cell(name), export.Cell(group), strconv.Itoa(count), status})
	}
	for _, s := range personal {
		if err := row(s.ClassName, s.StudentNumber, s.Name, "", s.Count); err != nil {
			return err
		}
	}
	for _, s := range grouped {
		if err := row(s.ClassName, s.StudentCode, s.Name, s.GroupName, s.AssetCount); err != nil {
			return err
		}
	}
	out.Flush()
	return out.Error()
}
