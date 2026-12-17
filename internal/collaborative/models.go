package collaborative

import (
	"fmt"
	"time"

	"sweet-camp/internal/session"
)

const (
	MaxStations = 50
)

type Campaign struct {
	ID               int64
	Slug             string
	ShareToken       string
	Title            string
	Subtitle         string
	Intro            string
	ActivityDate     string
	Deadline         string
	Archived         bool
	IsDefault        bool
	MapEnabled       bool
	Historical       bool
	GroupsOnly       bool
	NoFinale         bool
	FinaleID         int64
	FinaleNo         int
	FinaleOrder      int
	GroupCount       int
	StationCount     int
	SessionNo        int
	School, HeldOn   string
	AboutBG          string
	AboutSchool      string
	AboutMethod      string
	AboutSources     string
	AboutGuide       string
	MaxImageMB       int64
	MaxVideoMB       int64
	MaxTextChars     int
	MaxSubmitImages  int
	MaxSubmitVideos  int
	MaxSubmitMB      int64
	MaxPublishImages int
	MaxPublishVideos int
	CreatedAt        string

	StudentCount   int
	SubmittedCount int
	GroupPublished int
	CampAssetCount int
}

func (c Campaign) Editable(now time.Time) bool { return session.Editable(c.Deadline, c.Archived, now) }
func (c Campaign) DeadlineLabel() string       { return session.DeadlineLabel(c.Deadline) }
func (c Campaign) DeadlineInput() string       { return session.DeadlineInput(c.Deadline) }

func (c Campaign) StatusLabel(now time.Time) string {
	if c.Archived {
		return "已归档"
	}
	if c.Editable(now) {
		return "开放上传"
	}
	return "已截止"
}

type Station struct {
	ID           int64
	CampaignID   int64
	StationNo    int // Stable key for links and map assets.
	HistoryOrder int // Station number shown along the route.
	Name         string
	HistTime     string
	Location     string
	MapX         int
	MapY         int
	Story        string
	SourceLabel  string
	SourceURL    string
	TaskSummary  string
	IsFinale     bool
}

func (s Station) DisplayBadge(group *Group) string {
	label := "教学站"
	if s.IsFinale {
		label = "全营共同终点"
	} else if group != nil {
		label = group.Name
	}
	return fmt.Sprintf("第%d站 · %s", s.HistoryOrder, label)
}

type Group struct {
	ID         int64
	CampaignID int64
	GroupNo    int
	Name       string
	StationID  int64

	StationNo    int
	StationName  string
	HistoryOrder int
	Published    bool
	DraftTitle   string
	StudentCount int
}

type Student struct {
	ID           int64
	CampaignID   int64
	ClassName    string
	StudentCode  string
	Name         string
	GroupID      int64
	Token        string
	TokenResetAt string
	CreatedAt    string

	GroupNo      int
	GroupName    string
	StationNo    int
	StationName  string
	HistoryOrder int
	AssetCount   int
}

type Asset struct {
	ID               int64
	CampaignID       int64
	Scope            string
	StudentID        int64
	GroupID          int64
	StationID        int64
	Source           string
	Kind             string
	Title            string
	Body             string
	Filename         string
	PreviewFilename  string
	OriginalName     string
	MimeType         string
	SizeBytes        int64
	BatchID          string
	RequestID        string
	ContentHash      string
	DeletedByStudent bool
	CreatedAt        string

	StudentName  string
	ClassName    string
	StudentCode  string
	GroupNo      int
	GroupName    string
	StationNo    int
	StationName  string
	HistoryOrder int
	IsPublished  bool
}

func (a Asset) SourceLabel() string {
	switch a.Source {
	case "student":
		return "学生上传"
	case "teacher_for_student":
		return "教师代传"
	case "teacher_group":
		return "小组上传"
	case "teacher_camp":
		return "全营上传"
	default:
		return a.Source
	}
}

func (a Asset) KindLabel() string {
	switch a.Kind {
	case "image":
		return "图片"
	case "video":
		return "视频"
	case "note":
		return "文字感想"
	case "doc":
		return "Word文档"
	default:
		return a.Kind
	}
}

type DraftItem struct {
	AssetID int64  `json:"asset_id"`
	Role    string `json:"role"`
	Caption string `json:"caption"`
}

type Showcase struct {
	ID                 int64
	CampaignID         int64
	Scope              string
	GroupID            int64
	StationID          int64
	DraftTitle         string
	DraftSummary       string
	DraftProcess       string
	DraftReflection    string
	DraftCoverAssetID  int64
	DraftItemsJSON     string
	DraftVersion       int64
	PublishedVersionID int64
	UpdatedAt          string

	StationNo    int
	StationName  string
	HistoryOrder int
	GroupNo      int
	GroupName    string
	IsFinale     bool
	GroupsOnly   bool
}

type PublishVersion struct {
	ID             int64
	CampaignID     int64
	ShowcaseID     int64
	VersionNo      int
	Title          string
	Summary        string
	ProcessNote    string
	ReflectionNote string
	CoverPublicID  string
	PublishedAt    string
	WithdrawnAt    string
	Items          []PublishItem
}

type PublishItem struct {
	ID              int64
	VersionID       int64
	CampaignID      int64
	SourceAssetID   int64
	PublicID        string
	Role            string
	Kind            string
	Title           string
	Body            string
	Caption         string
	Filename        string
	PreviewFilename string
	OriginalName    string
	MimeType        string
	SortOrder       int
}

func (a Asset) NameFallback() string {
	if a.StudentName != "" {
		return a.StudentName
	}
	return "未命名"
}

func ValidShowcaseRole(role string) string {
	switch role {
	case "big_map", "group_photo", "greeting_card":
		return role
	default:
		return "gallery"
	}
}
