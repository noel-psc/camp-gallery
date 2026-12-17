package individual

import (
	"time"

	"sweet-camp/internal/media"
	"sweet-camp/internal/session"
)

type Activity struct {
	ID, SessionNo              int64
	School, HeldOn             string
	Title, Deadline, CreatedAt string
	Archived                   bool
	Students, Submitted, Works int
}

func (c Activity) Editable(now time.Time) bool { return session.Editable(c.Deadline, c.Archived, now) }
func (c Activity) DeadlineLabel() string       { return session.DeadlineLabel(c.Deadline) }
func (c Activity) DeadlineInput() string {
	deadline, _ := time.Parse(time.RFC3339, c.Deadline)
	return deadline.In(session.Shanghai).Format("2006-01-02T15:04:05")
}

func (a Activity) Completion() int {
	if a.Students == 0 {
		return 0
	}
	return a.Submitted * 100 / a.Students
}

type Student struct {
	ID, ActivityID                        int64
	ClassName, Name, StudentNumber, Token string
	Count                                 int
}

type Work struct {
	PreviewFilename                          string
	ID, StudentID                            int64
	Filename, OriginalName, Title, CreatedAt string
	ArticleText                              string
}

func (w Work) IsArticle() bool  { return media.Extension(w.Filename) == ".txt" }
func (w Work) IsDocument() bool { return media.Extension(w.Filename) == ".docx" }

func (w Work) IsVideo() bool {
	switch media.Extension(w.Filename) {
	case ".mp4", ".webm", ".mov":
		return true
	}
	return false
}
