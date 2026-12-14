package session

import (
	"time"
)

var Shanghai = time.FixedZone("CST", 8*60*60)

func Editable(deadlineText string, archived bool, now time.Time) bool {
	deadline, err := time.Parse(time.RFC3339, deadlineText)
	return err == nil && !archived && !now.After(deadline)
}

func DeadlineLabel(deadlineText string) string {
	deadline, err := time.Parse(time.RFC3339, deadlineText)
	if err != nil {
		return deadlineText
	}
	return deadline.In(Shanghai).Format("2006年01月02日 15:04")
}

func DeadlineInput(deadlineText string) string {
	deadline, err := time.Parse(time.RFC3339, deadlineText)
	if err != nil {
		return ""
	}
	return deadline.In(Shanghai).Format("2006-01-02T15:04:05")
}
