package app

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/media"
	"sweet-camp/internal/storage"
)

type collaborativeUploadTarget struct {
	Campaign               collaborative.Campaign
	Scope                  string // student | group | camp
	StudentID              int64
	StudentToken           string
	GroupID                int64
	StationID              int64
	Source                 string // student | teacher_for_student | teacher_group | teacher_camp
	IsTeacher              bool
	RequireBackfillConfirm bool
	RedirectURL            string
	AllowAutoDraft         bool
}

func (a *App) resolveCollaborativeUploadTarget(ctx context.Context, target *collaborativeUploadTarget, getField func(string) string) (int, string) {
	if target.RequireBackfillConfirm && getField("backfill_confirm") != "1" {
		return 403, "本期活动已归档，请刷新教师代传页，勾选“确认补录到本期活动”后再提交。"
	}
	if !target.IsTeacher {
		return 0, ""
	}
	switch target.Scope {
	case "student":
		if target.StudentID == 0 {
			sid, err := parseID(getField("student_id"))
			if err != nil {
				return 400, "请选择要代传的学生"
			}
			st, err := collaborative.GetStudentByID(ctx, a.db, target.Campaign.ID, sid)
			if err != nil {
				return 404, "所选学生不存在"
			}
			grp, err := collaborative.GetGroupByNo(ctx, a.db, target.Campaign.ID, st.GroupNo)
			if err != nil {
				return 404, "所选学生小组不存在"
			}
			target.StudentID = st.ID
			target.GroupID = grp.ID
			target.StationID = grp.StationID
		}
	case "group":
		if target.GroupID == 0 {
			gid, err := parseID(getField("group_id"))
			if err != nil {
				return 400, "请选择目标小组"
			}
			var stationID int64
			err = a.db.QueryRowContext(ctx, "SELECT station_id FROM session_groups WHERE campaign_id=? AND id=?", target.Campaign.ID, gid).Scan(&stationID)
			if err != nil {
				return 404, "所选小组不存在"
			}
			target.GroupID = gid
			target.StationID = stationID
		}
	case "camp":
		if target.Campaign.FinaleID == 0 {
			return 400, "本期未设置全营成果"
		}
		target.StationID = target.Campaign.FinaleID
	}
	return 0, ""
}

type collaborativeStagedUpload struct {
	Kind         string
	OriginalName string
	Filename     string
	MimeType     string
	SizeBytes    int64
	Hash         string
	StagePath    string
	RequestID    string
}

const (
	collaborativeMaxDocMB = 20
	collaborativeMaxFiles = 100
)

// Both upload pages use the same extension mapping and limits as the receiver.
type collaborativeUploadLimits struct {
	Accept, Formats                  string
	MaxImageMB, MaxVideoMB, MaxDocMB int64
	MaxFiles                         int
}

var collaborativeUploadAccept, collaborativeUploadFormats = func() (string, string) {
	formats := make(map[string]string)
	var exts []string
	for ext := range storage.MediaExtensions {
		formats[ext] = media.Kind(ext)
		exts = append(exts, ext)
	}
	slices.Sort(exts)
	encoded, _ := json.Marshal(formats)
	return strings.Join(exts, ","), string(encoded)
}()

func (p collaborativePage) UploadLimits() collaborativeUploadLimits {
	return collaborativeUploadLimits{
		Accept:     collaborativeUploadAccept,
		Formats:    collaborativeUploadFormats,
		MaxImageMB: min(p.Campaign.MaxImageMB, p.MaxUploadMB),
		MaxVideoMB: min(p.Campaign.MaxVideoMB, p.MaxUploadMB),
		MaxDocMB:   min(collaborativeMaxDocMB, p.MaxUploadMB),
		MaxFiles:   collaborativeMaxFiles,
	}
}

func (a *App) collaborativeUploadError(w http.ResponseWriter, r *http.Request, status int, msg, field string) {
	if wantsJSON(r) {
		writeAPIError(w, status, msg, field)
		return
	}
	a.collaborativeFail(w, r, "", status, msg)
}
